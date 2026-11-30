//go:build integration

package store

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

func TestBudgetsMigrationBackfillsExistingAgents(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)

	// Apply only 0001–0008 first so the fixtures exercise the upgrade path.
	names, err := fs.Glob(migrations.FS, "000[1-8]_*.sql")
	if err != nil {
		t.Fatal(err)
	}
	beforeBudgets := make(fstest.MapFS, len(names))
	for _, name := range names {
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		beforeBudgets[name] = &fstest.MapFile{Data: body}
	}
	if applied, err := NewMigrator(pool, beforeBudgets, nil).Migrate(ctx); err != nil || applied != 8 {
		t.Fatalf("migrate through 0008: applied %d migrations, err %v", applied, err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO agents (name, status) VALUES ('existing-active', 'active'), ('existing-paused', 'paused')"); err != nil {
		t.Fatalf("insert preexisting agents: %v", err)
	}

	body, err := migrations.FS.ReadFile("0009_budgets.sql")
	if err != nil {
		t.Fatal(err)
	}
	beforeBudgets["0009_budgets.sql"] = &fstest.MapFile{Data: body}
	if applied, err := NewMigrator(pool, beforeBudgets, nil).Migrate(ctx); err != nil || applied != 1 {
		t.Fatalf("migrate 0009: applied %d migrations, err %v", applied, err)
	}

	const zeroedBudgets = `SELECT count(*) FROM budgets b JOIN agents a ON a.id = b.agent_id
		WHERE b.limit_amount = 0 AND b.reserved = 0 AND b.spent = 0 AND b.updated_at IS NOT NULL`
	if n := count(t, pool, zeroedBudgets); n != 2 {
		t.Fatalf("zeroed budgets for preexisting agents = %d, want 2", n)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin agent creation: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var agentID string
	if err := tx.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('new-agent') RETURNING id::text").Scan(&agentID); err != nil {
		t.Fatalf("insert new agent: %v", err)
	}
	var limit, reserved, spent int64
	var hasTimestamp bool
	if err := tx.QueryRow(ctx, `SELECT limit_amount, reserved, spent, updated_at IS NOT NULL
		FROM budgets WHERE agent_id = $1`, agentID).Scan(&limit, &reserved, &spent, &hasTimestamp); err != nil {
		t.Fatalf("read budget for new agent: %v", err)
	}
	if limit != 0 || reserved != 0 || spent != 0 || !hasTimestamp {
		t.Fatalf("new agent budget = (%d, %d, %d, timestamp present: %t), want (0, 0, 0, true)",
			limit, reserved, spent, hasTimestamp)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit agent creation: %v", err)
	}
}

func TestBudgetsMigrationConstraints(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	if _, err := NewMigrator(pool, migrations.FS, nil).Migrate(ctx); err != nil {
		t.Fatalf("migrate budgets: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO agents (name) VALUES ('budget-constraints')"); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	// Allow usage equal to the limit, including at the upper end of BIGINT.
	const maxLimitUpdate = "UPDATE budgets SET limit_amount = 9223372036854775807, reserved = 9223372036854775806, spent = 1"
	if tag, err := pool.Exec(ctx, maxLimitUpdate); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("update budget to the limit: affected %d rows, err %v", tag.RowsAffected(), err)
	}

	for _, tc := range []struct {
		name       string
		sql        string
		code       string
		constraint string
	}{
		{"negative limit", "UPDATE budgets SET limit_amount = -1, reserved = 0, spent = 0", "23514", "budgets_limit_nonnegative"},
		{"negative reserved", "UPDATE budgets SET reserved = -1", "23514", "budgets_reserved_nonnegative"},
		{"negative spent", "UPDATE budgets SET spent = -1", "23514", "budgets_spent_nonnegative"},
		{"usage above limit", "UPDATE budgets SET limit_amount = 100, reserved = 60, spent = 41", "23514", "budgets_within_limit"},
		{"usage exceeds bigint", "UPDATE budgets SET spent = 2", "23514", "budgets_within_limit"},
		{"duplicate budget", "INSERT INTO budgets (agent_id) SELECT id FROM agents", "23505", "budgets_pkey"},
		{"missing agent", "INSERT INTO budgets (agent_id) VALUES ('00000000-0000-0000-0000-000000000000')", "23503", "budgets_agent_id_fkey"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := pool.Exec(t.Context(), tc.sql)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != tc.code || pgErr.ConstraintName != tc.constraint {
				t.Fatalf("got %v, want SQLSTATE %s from %s", err, tc.code, tc.constraint)
			}
		})
	}
}
