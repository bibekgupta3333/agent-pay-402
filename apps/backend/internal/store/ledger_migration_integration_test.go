//go:build integration

package store

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

const ledgerRevenueAccount = "merchant:0193a0b0-0000-7000-8000-000000000001:revenue"

func TestAgentCreatesLedgerAccountsInSameTransaction(t *testing.T) {
	pool := migratedLedgerDB(t)
	ctx := t.Context()
	tx := beginLedgerTx(t, pool)
	const agentID = "0193a0b0-0000-7000-8000-000000000011"
	if _, err := tx.Exec(ctx, "INSERT INTO agents (id, name) VALUES ($1, 'Ledger agent')", agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	var accounts int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM accounts
		WHERE agent_id = $1 AND code IN ('agent:' || $1 || ':available',
			'agent:' || $1 || ':reserved', 'agent:' || $1 || ':spent')`, agentID).Scan(&accounts)
	if err != nil || accounts != 3 {
		t.Fatalf("agent accounts = %d, query error = %v", accounts, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("roll back agent: %v", err)
	}
	if n := count(t, pool, "SELECT count(*) FROM accounts WHERE agent_id IS NOT NULL"); n != 0 {
		t.Fatalf("found %d agent accounts after rollback", n)
	}
}

func TestPostingsAreAppendOnly(t *testing.T) {
	pool := migratedLedgerDB(t)
	ctx := t.Context()
	tx := beginLedgerTx(t, pool)
	entry := insertLedgerEntry(t, tx)
	// Separate statements must be able to insert individually unbalanced legs.
	insertLedgerPosting(t, tx, entry, "chain:inbound", -50_000)
	insertLedgerPosting(t, tx, entry, ledgerRevenueAccount, 50_000)
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit balanced entry: %v", err)
	}

	for _, tc := range []struct {
		name string
		sql  string
	}{
		{"update posting", "UPDATE postings SET amount = amount + 1"},
		{"delete posting", "DELETE FROM postings"},
		{"truncate postings", "TRUNCATE postings"},
		{"update entry", "UPDATE journal_entries SET memo = 'changed'"},
		{"delete entry", "DELETE FROM journal_entries"},
		{"truncate ledger", "TRUNCATE journal_entries, postings"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := pool.Exec(t.Context(), tc.sql)
			requireLedgerSQLState(t, err, "23001") // restrict_violation
		})
	}
	if n := count(t, pool, "SELECT count(*) FROM journal_entries"); n != 1 {
		t.Fatalf("journal entries = %d, want 1", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM postings"); n != 2 {
		t.Fatalf("postings = %d, want 2", n)
	}
}

func TestUnbalancedEntryFailsAtCommit(t *testing.T) {
	pool := migratedLedgerDB(t)
	ctx := t.Context()
	tx := beginLedgerTx(t, pool)
	first, second := insertLedgerEntry(t, tx), insertLedgerEntry(t, tx)

	// The transaction sums to zero overall, but each journal entry is unbalanced.
	// Each entry's total also falls outside the BIGINT range.
	insertLedgerPosting(t, tx, first, "chain:inbound", math.MinInt64)
	insertLedgerPosting(t, tx, first, ledgerRevenueAccount, -1)
	insertLedgerPosting(t, tx, second, "chain:inbound", math.MaxInt64)
	insertLedgerPosting(t, tx, second, ledgerRevenueAccount, 2)

	pgErr := requireLedgerSQLState(t, tx.Commit(ctx), "23514") // check_violation
	if pgErr.ConstraintName != "postings_balanced" {
		t.Fatalf("commit failed on constraint %q, want postings_balanced", pgErr.ConstraintName)
	}
	if n := count(t, pool, "SELECT count(*) FROM journal_entries"); n != 0 {
		t.Fatalf("journal entries after rejected commit = %d, want 0", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM postings"); n != 0 {
		t.Fatalf("postings after rejected commit = %d, want 0", n)
	}
}

func TestJournalWithoutPostingsFailsAtCommit(t *testing.T) {
	pool := migratedLedgerDB(t)
	tx := beginLedgerTx(t, pool)
	insertLedgerEntry(t, tx)

	pgErr := requireLedgerSQLState(t, tx.Commit(t.Context()), "23514")
	if pgErr.ConstraintName != "postings_balanced" {
		t.Fatalf("commit failed on constraint %q, want postings_balanced", pgErr.ConstraintName)
	}
	if n := count(t, pool, "SELECT count(*) FROM journal_entries"); n != 0 {
		t.Fatalf("empty journal persisted: %d entries", n)
	}
}

func TestBalancedAppendToCommittedJournalIsRejected(t *testing.T) {
	pool := migratedLedgerDB(t)
	ctx := t.Context()
	tx := beginLedgerTx(t, pool)
	entry := insertLedgerEntry(t, tx)
	insertLedgerPosting(t, tx, entry, "chain:inbound", -50_000)
	insertLedgerPosting(t, tx, entry, ledgerRevenueAccount, 50_000)
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit original journal: %v", err)
	}

	_, err := pool.Exec(ctx, `
INSERT INTO postings (entry_id, account_id, amount)
SELECT $1, id, CASE WHEN code = 'chain:inbound' THEN -1 ELSE 1 END
FROM accounts WHERE code IN ('chain:inbound', $2)`, entry, ledgerRevenueAccount)
	pgErr := requireLedgerSQLState(t, err, "23001")
	if pgErr.ConstraintName != "postings_creation_transaction" {
		t.Fatalf("append failed on constraint %q, want postings_creation_transaction", pgErr.ConstraintName)
	}
	if n := count(t, pool, "SELECT count(*) FROM postings"); n != 2 {
		t.Fatalf("postings after rejected append = %d, want 2", n)
	}
}

func TestLedgerPostingsAcrossSavepoints(t *testing.T) {
	pool := migratedLedgerDB(t)
	ctx := t.Context()
	tx := beginLedgerTx(t, pool)

	headerTx, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The DB must replace an explicit transaction ID supplied by the writer.
	var entry int64
	if err := headerTx.QueryRow(ctx, `
INSERT INTO journal_entries (kind, created_xid) VALUES ('sale', '0')
RETURNING id`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	if err := headerTx.Commit(ctx); err != nil {
		t.Fatalf("release header savepoint: %v", err)
	}

	legsTx, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	insertLedgerPosting(t, legsTx, entry, "chain:inbound", -50_000)
	if err := legsTx.Commit(ctx); err != nil {
		t.Fatalf("release posting savepoint: %v", err)
	}
	insertLedgerPosting(t, tx, entry, ledgerRevenueAccount, 50_000)
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit journal spanning savepoints: %v", err)
	}
}

func TestLedgerBalanceRecheckedAfterEarlyConstraintCheck(t *testing.T) {
	pool := migratedLedgerDB(t)
	ctx := t.Context()
	tx := beginLedgerTx(t, pool)
	entry := insertLedgerEntry(t, tx)
	insertLedgerPosting(t, tx, entry, "chain:inbound", -50_000)
	insertLedgerPosting(t, tx, entry, ledgerRevenueAccount, 50_000)

	for _, query := range []string{
		"SET CONSTRAINTS postings_balanced IMMEDIATE",
		"SET CONSTRAINTS postings_balanced DEFERRED",
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	insertLedgerPosting(t, tx, entry, ledgerRevenueAccount, 1)
	pgErr := requireLedgerSQLState(t, tx.Commit(ctx), "23514")
	if pgErr.ConstraintName != "postings_balanced" {
		t.Fatalf("commit failed on constraint %q, want postings_balanced", pgErr.ConstraintName)
	}
}

func migratedLedgerDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := freshDB(t)
	if _, err := NewMigrator(pool, migrations.FS, nil).Migrate(t.Context()); err != nil {
		t.Fatalf("migrate ledger: %v", err)
	}
	return pool
}

func beginLedgerTx(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin ledger transaction: %v", err)
	}
	t.Cleanup(func() {
		_ = tx.Rollback(context.Background())
	})
	return tx
}

func insertLedgerEntry(t *testing.T, tx pgx.Tx) int64 {
	t.Helper()
	var id int64
	if err := tx.QueryRow(t.Context(), "INSERT INTO journal_entries (kind) VALUES ('sale') RETURNING id").Scan(&id); err != nil {
		t.Fatalf("insert journal entry: %v", err)
	}
	return id
}

func insertLedgerPosting(t *testing.T, tx pgx.Tx, entry int64, account string, amount int64) {
	t.Helper()
	const query = `INSERT INTO postings (entry_id, account_id, amount)
		VALUES ($1, (SELECT id FROM accounts WHERE code = $2), $3)`
	if _, err := tx.Exec(t.Context(), query, entry, account, amount); err != nil {
		t.Fatalf("insert posting: %v", err)
	}
}

func requireLedgerSQLState(t *testing.T, err error, code string) *pgconn.PgError {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("got %v, want PostgreSQL SQLSTATE %s", err, code)
	}
	return pgErr
}
