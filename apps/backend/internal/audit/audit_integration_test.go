//go:build integration

package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/audit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const price money.Amount = 50_000

func TestAuditClean(t *testing.T) {
	db, agent := newFixture(t)
	// A payment with no transitions still replays to CREATED.
	newPayment(t, db, agent, "created")
	denied := newPayment(t, db, agent, "denied")
	failed := newPayment(t, db, agent, "failed")
	settled := newPayment(t, db, agent, "settled")
	unknown := newPayment(t, db, agent, "unknown")

	budgets := budget.New(ledger.New(db), clock.System{})
	err := store.New(db).WithTx(t.Context(), func(tx pgx.Tx) error {
		exec(t, tx, "INSERT INTO payment_events (payment_id, to_state, event) VALUES ($1, 'CREATED', 'created')", denied)
		advance(t, tx, denied, payment.EventPolicyDeny)
		if err := budgets.Fund(t.Context(), tx, agent, 3*price); err != nil {
			return err
		}
		for _, id := range []string{failed, settled, unknown} {
			if err := store.ApproveAndReserve(t.Context(), tx, budgets, id, 1); err != nil {
				return err
			}
		}
		advance(t, tx, failed, payment.EventAbandon)
		advance(t, tx, settled, payment.EventSign, payment.EventSubmit, payment.EventSettleOK)
		advance(t, tx, unknown, payment.EventSign, payment.EventSubmit, payment.EventOutcomeUnknown)
		if err := budgets.Release(t.Context(), tx, failed, agent, price); err != nil {
			return err
		}
		return budgets.Settle(t.Context(), tx, settled, agent, price)
	})
	if err != nil {
		t.Fatal(err)
	}

	if got, err := audit.Check(t.Context(), db); err != nil || len(got) != 0 {
		t.Fatalf("audit of valid history and ledger: %v, err %v", got, err)
	}
}

func TestAuditDetectsPlantedViolations(t *testing.T) {
	t.Run("INV-1 unbalanced entry", func(t *testing.T) {
		db, _ := newFixture(t)
		var entry string
		err := store.New(db).WithTx(t.Context(), func(tx pgx.Tx) error {
			exec(t, tx, "ALTER TABLE postings DISABLE TRIGGER postings_balanced")
			// When the schema also checks journal headers, disable only the balance
			// trigger. Keep the creation-transaction and append-only guards active.
			exec(t, tx, `DO $$
				BEGIN
					IF EXISTS (SELECT 1 FROM pg_trigger
						WHERE tgrelid = 'journal_entries'::regclass AND tgname = 'postings_balanced') THEN
						ALTER TABLE journal_entries DISABLE TRIGGER postings_balanced;
					END IF;
				END
			$$`)
			if err := tx.QueryRow(t.Context(), "INSERT INTO journal_entries (kind) VALUES ('fund') RETURNING id::text").Scan(&entry); err != nil {
				return err
			}
			exec(t, tx, "INSERT INTO postings (entry_id, account_id, amount) SELECT $1, id, 1 FROM accounts WHERE code = 'treasury'", entry)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		requireFinding(t, db, "INV-1", "journal entry "+entry, "posting sum=1")
	})

	t.Run("INV-2 drifted counter", func(t *testing.T) {
		db, agent := newFixture(t)
		exec(t, db, "UPDATE budgets SET limit_amount = 10, spent = 1")
		requireFinding(t, db, "INV-2", "agent "+agent, "budget reserved=0, spent=1")
	})

	t.Run("INV-2 funding drift", func(t *testing.T) {
		db, agent := newFixture(t)
		exec(t, db, "UPDATE budgets SET limit_amount = 10")
		requireFinding(t, db, "INV-2", "agent "+agent, "available=10; ledger reserved=0, spent=0, available=0")
	})

	t.Run("INV-3 over limit", func(t *testing.T) {
		db, agent := newFixture(t)
		exec(t, db, "ALTER TABLE budgets DROP CONSTRAINT budgets_within_limit")
		exec(t, db, "UPDATE budgets SET limit_amount = 9223372036854775807, reserved = 9223372036854775807, spent = 1")
		requireFinding(t, db, "INV-3", "agent "+agent, "spent=1, limit=9223372036854775807")
	})

	t.Run("INV-4 duplicate settlements", func(t *testing.T) {
		db, agent := newFixture(t)
		first := newPayment(t, db, agent, "same-key")
		second := newPayment(t, db, agent, "second")
		third := newPayment(t, db, agent, "third")
		exec(t, db, `ALTER TABLE payments
			DROP CONSTRAINT payments_nonce_key, DROP CONSTRAINT payments_agent_id_idempotency_key_key,
			DROP CONSTRAINT payments_tx_hash_key`)
		// Hash uniqueness applies even to a payment outside SETTLED. Its duplicate
		// key and nonce must not inflate the settled-only groups.
		hash := "0x" + strings.Repeat("12", 32)
		exec(t, db, "UPDATE payments SET state = 'SETTLED', tx_hash = $2 WHERE id = $1", first, hash)
		exec(t, db, `UPDATE payments SET idempotency_key = 'same-key',
			nonce = (SELECT nonce FROM payments WHERE id = $1), tx_hash = $2,
			payer = '0xabc0000000000000000000000000000000000000',
			state = CASE WHEN id = $3 THEN 'SETTLED' ELSE 'UNKNOWN' END
			WHERE id IN ($3, $4)`, first, hash, second, third)

		found := findings(t, db, "INV-4")
		if len(found) != 3 {
			t.Fatalf("got %v, want one duplicate each for payer/nonce, agent/key and hash", found)
		}
		for i, prefix := range []string{"agent " + agent + " idempotency key", "payer 0xabc", "transaction " + hash} {
			row := found[i]
			if !strings.HasPrefix(row.Subject, prefix) ||
				!strings.Contains(row.Detail, first) || !strings.Contains(row.Detail, second) ||
				strings.Contains(row.Detail, third) != (i == 2) {
				t.Errorf("unexpected duplicate group: %s", row)
			}
		}
	})

	t.Run("INV-5 stray reservation", func(t *testing.T) {
		db, agent := newFixture(t)
		id := newPayment(t, db, agent, "denied")
		err := store.New(db).WithTx(t.Context(), func(tx pgx.Tx) error {
			advance(t, tx, id, payment.EventPolicyDeny)
			reserve, err := ledger.ReserveEntry(id, agent, price)
			post(t, db, tx, reserve, err)
			exec(t, tx, "UPDATE budgets SET limit_amount = $1, reserved = $1", price)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		requireFinding(t, db, "INV-5", "payment "+id, "DENIED: reserved=50000 (want 0)")
	})

	t.Run("INV-5 unmatched hold", func(t *testing.T) {
		db, agent := newFixture(t)
		budgets := budget.New(ledger.New(db), clock.System{})
		err := store.New(db).WithTx(t.Context(), func(tx pgx.Tx) error {
			if err := budgets.Fund(t.Context(), tx, agent, price); err != nil {
				return err
			}
			post(t, db, tx, ledger.Entry{
				Kind: ledger.KindReserve,
				Postings: []ledger.Posting{
					{Account: "agent:" + agent + ":available", Amount: -price},
					{Account: "agent:" + agent + ":reserved", Amount: price},
				},
			}, nil)
			exec(t, tx, "UPDATE budgets SET reserved = $1 WHERE agent_id = $2", price, agent)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		requireFinding(t, db, "INV-5", "agent "+agent, "budget reserved=50000, in-flight payment total=0")
	})

	t.Run("INV-5 wide reservation total", func(t *testing.T) {
		db, agent := newFixture(t)
		first := newPayment(t, db, agent, "first")
		second := newPayment(t, db, agent, "second")
		err := store.New(db).WithTx(t.Context(), func(tx pgx.Tx) error {
			exec(t, tx, "ALTER TABLE payments DISABLE TRIGGER payments_require_policy_aware_reservation")
			exec(t, tx, "UPDATE payments SET state = 'RESERVED', amount = $1 WHERE id IN ($2, $3)", money.Max, first, second)
			exec(t, tx, "ALTER TABLE payments ENABLE TRIGGER payments_require_policy_aware_reservation")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		requireFinding(t, db, "INV-5", "agent "+agent, "budget reserved=0, in-flight payment total=18446744073709551614")
	})

	t.Run("INV-6 illegal history", func(t *testing.T) {
		db, agent := newFixture(t)
		illegal := newPayment(t, db, agent, "illegal")
		mismatch := newPayment(t, db, agent, "mismatch")
		exec(t, db, `INSERT INTO payment_events (payment_id, from_state, to_state, event)
			VALUES ($1, 'CREATED', 'RESERVED', 'reserve'), ($2, 'CREATED', 'APPROVED', 'policy_allow')`,
			illegal, mismatch)
		requireFinding(t, db, "INV-6", "payment "+illegal, "illegal transition")
		requireFinding(t, db, "INV-6", "payment "+mismatch, "history ends at APPROVED, stored state is CREATED")
	})

	t.Run("INV-6 committed approval", func(t *testing.T) {
		db, agent := newFixture(t)
		id := newPayment(t, db, agent, "approved")
		err := store.New(db).WithTx(t.Context(), func(tx pgx.Tx) error {
			exec(t, tx, "ALTER TABLE payments DISABLE TRIGGER payments_no_committed_approved")
			exec(t, tx, "ALTER TABLE payments DISABLE TRIGGER payments_require_policy_aware_reservation")
			exec(t, tx, "UPDATE payments SET state = 'APPROVED', version = version + 1 WHERE id = $1", id)
			exec(t, tx, `INSERT INTO payment_events (payment_id, from_state, to_state, event)
				VALUES ($1, 'CREATED', 'APPROVED', 'policy_allow')`, id)
			exec(t, tx, "ALTER TABLE payments ENABLE TRIGGER payments_no_committed_approved")
			exec(t, tx, "ALTER TABLE payments ENABLE TRIGGER payments_require_policy_aware_reservation")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		requireFinding(t, db, "INV-6", "payment "+id, "APPROVED cannot be a committed state")
	})
}

func newFixture(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	db := storetest.MigratedDB(t)
	var agent string
	if err := db.QueryRow(t.Context(), "INSERT INTO agents (name) VALUES ('audit fixture') RETURNING id::text").Scan(&agent); err != nil {
		t.Fatal(err)
	}
	return db, agent
}

func newPayment(t *testing.T, db *pgxpool.Pool, agent, key string) string {
	t.Helper()
	var id string
	err := db.QueryRow(t.Context(), `INSERT INTO payments
		(agent_id, service_id, idempotency_key, state, request, amount, network, asset, pay_to, payer,
		 nonce, signed_payload, valid_before)
		SELECT $1, id, $2, 'CREATED', '{}', $3, network, asset, pay_to,
		       '0xAbc0000000000000000000000000000000000000',
		       decode(repeat(md5($2), 2), 'hex'), '{}', now() + interval '1 minute'
		FROM services WHERE gateway_path = '/paid/market-data' RETURNING id::text`, agent, key, price).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func advance(t *testing.T, tx pgx.Tx, id string, events ...payment.Event) {
	t.Helper()
	var state payment.State
	var version int
	if err := tx.QueryRow(t.Context(), "SELECT state, version FROM payments WHERE id = $1", id).Scan(&state, &version); err != nil {
		t.Fatal(err)
	}
	for i, event := range events {
		next, err := store.Transition(t.Context(), tx, id, state, version+i, event)
		if err != nil {
			t.Fatal(err)
		}
		state = next
	}
}

func post(t *testing.T, db *pgxpool.Pool, tx pgx.Tx, entry ledger.Entry, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.New(db).Post(t.Context(), tx, entry); err != nil {
		t.Fatal(err)
	}
}

func exec(t *testing.T, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func findings(t *testing.T, db *pgxpool.Pool, invariant string) []audit.Violation {
	t.Helper()
	all, err := audit.Check(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	var result []audit.Violation
	for _, finding := range all {
		if finding.Invariant == invariant {
			result = append(result, finding)
		}
	}
	return result
}

func requireFinding(t *testing.T, db *pgxpool.Pool, invariant, subject, detail string) {
	t.Helper()
	got := findings(t, db, invariant)
	for _, row := range got {
		if row.Subject == subject && strings.Contains(row.Detail, detail) {
			return
		}
	}
	t.Fatalf("got %v, want %s %s containing %q", got, invariant, subject, detail)
}
