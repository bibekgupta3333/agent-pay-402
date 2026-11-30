//go:build integration

package budget_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestTopUpUpdatesCounterAndLedger(t *testing.T) {
	f := newBudgetFixture(t)
	ctx := t.Context()
	rolledBack := errors.New("caller rolled back")
	err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
		if err := f.repo.Fund(ctx, tx, f.agentID, 2*money.USDC); err != nil {
			return err
		}
		return rolledBack
	})
	if !errors.Is(err, rolledBack) {
		t.Fatalf("top up in rolled-back transaction: got %v, want %v", err, rolledBack)
	}
	f.requireClean(t, counters{}, 0)

	err = f.db.WithTx(ctx, func(tx pgx.Tx) error {
		return f.repo.Fund(ctx, tx, f.agentID, -money.Unit)
	})
	if !errors.Is(err, money.ErrNotPositive) {
		t.Fatalf("negative fund: got %v, want %v", err, money.ErrNotPositive)
	}

	f.fund(t, 3*money.USDC)
	f.fund(t, 2*money.USDC)
	f.requireClean(t, counters{limit: 5 * money.USDC}, 2)

	treasury, err := f.journal.Balance(ctx, "treasury")
	if err != nil || treasury != -5*money.USDC {
		t.Fatalf("treasury balance = %d, err %v, want -5000000", treasury, err)
	}
	var updatedAt time.Time
	if err := f.pool.QueryRow(ctx, "SELECT updated_at FROM budgets WHERE agent_id = $1", f.agentID).Scan(&updatedAt); err != nil {
		t.Fatal(err)
	}
	if want := f.clock.Now(); !updatedAt.Equal(want) {
		t.Fatalf("updated_at = %v, want %v", updatedAt, want)
	}
}

func TestReserveInsufficientBudget(t *testing.T) {
	f := newBudgetFixture(t)
	ctx := t.Context()
	f.fund(t, money.USDC)
	payment := f.payments(t, 1, money.USDC+1)[0]
	err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
		return f.repo.Reserve(ctx, tx, payment, f.agentID, money.USDC+1)
	})
	if !errors.Is(err, budget.ErrInsufficientBudget) {
		t.Fatalf("reserve above limit: got %v, want %v", err, budget.ErrInsufficientBudget)
	}
	f.requireClean(t, counters{limit: money.USDC}, 1)
}

func TestSettleAndReleaseMatchLedger(t *testing.T) {
	f := newBudgetFixture(t)
	ctx := t.Context()
	const amount = 2 * money.USDC
	f.fund(t, 5*money.USDC)
	payments := f.payments(t, 2, amount)
	for _, payment := range payments {
		if err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
			return f.repo.Reserve(ctx, tx, payment, f.agentID, amount)
		}); err != nil {
			t.Fatalf("reserve payment: %v", err)
		}
	}
	f.requireClean(t, counters{limit: 5 * money.USDC, reserved: 2 * amount}, 3)

	if err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
		return f.repo.Settle(ctx, tx, payments[0], f.agentID, amount)
	}); err != nil {
		t.Fatalf("settle payment: %v", err)
	}
	f.requireClean(t, counters{limit: 5 * money.USDC, reserved: amount, spent: amount}, 4)

	// A valid counter update followed by a failed journal INSERT must leave the
	// caller free to commit a valid movement in the same transaction.
	if err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
		const missingPayment = "00000000-0000-0000-0000-000000000000"
		err := f.repo.Release(ctx, tx, missingPayment, f.agentID, amount)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
			t.Fatalf("release missing payment: got %v, want foreign key violation", err)
		}
		return f.repo.Release(ctx, tx, payments[1], f.agentID, amount)
	}); err != nil {
		t.Fatalf("release payment after failed journal insert: %v", err)
	}
	f.requireClean(t, counters{limit: 5 * money.USDC, spent: amount}, 5)

	for _, operation := range []struct {
		name string
		run  func(context.Context, pgx.Tx, string, string, money.Amount) error
	}{
		{"settle", f.repo.Settle},
		{"release", f.repo.Release},
	} {
		t.Run(operation.name+" without reserved funds", func(t *testing.T) {
			err := f.db.WithTx(t.Context(), func(tx pgx.Tx) error {
				return operation.run(t.Context(), tx, payments[1], f.agentID, amount)
			})
			if !errors.Is(err, budget.ErrInsufficientReserved) {
				t.Fatalf("got %v, want %v", err, budget.ErrInsufficientReserved)
			}
		})
	}
	f.requireClean(t, counters{limit: 5 * money.USDC, spent: amount}, 5)
}

func TestConcurrentReservationsNeverOverspend(t *testing.T) {
	f := newBudgetFixture(t)
	const (
		attempts = 1000
		limit    = 10 * money.USDC
		amount   = 50_000 * money.Unit
		admitted = 200
	)
	f.fund(t, limit)
	payments := f.payments(t, attempts, amount)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	start := make(chan struct{})
	results := make(chan error, attempts)
	for _, payment := range payments {
		go func() {
			<-start
			results <- f.db.WithTx(ctx, func(tx pgx.Tx) error {
				return f.repo.Reserve(ctx, tx, payment, f.agentID, amount)
			})
		}()
	}
	close(start)

	var succeeded, denied, unexpected int
	var firstUnexpected error
	for range attempts {
		err := <-results
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, budget.ErrInsufficientBudget):
			denied++
		default:
			unexpected++
			if firstUnexpected == nil {
				firstUnexpected = err
			}
		}
	}
	if succeeded != admitted || denied != attempts-admitted || unexpected != 0 {
		t.Errorf("reservations: %d succeeded, %d insufficient, %d unexpected (%v); want 200 succeeded and 800 insufficient",
			succeeded, denied, unexpected, firstUnexpected)
	}
	f.requireClean(t, counters{limit: limit, reserved: limit}, 1+admitted)
}

type counters struct {
	limit    money.Amount
	reserved money.Amount
	spent    money.Amount
}

type budgetFixture struct {
	pool    *pgxpool.Pool
	db      *store.Store
	journal *ledger.Ledger
	repo    *budget.Repository
	clock   *clock.Fake
	agentID string
}

func newBudgetFixture(t *testing.T) budgetFixture {
	t.Helper()
	pool := storetest.MigratedDB(t)
	journal := ledger.New(pool)
	clk := clock.NewFake(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	f := budgetFixture{
		pool: pool, db: store.New(pool), journal: journal, repo: budget.New(journal, clk), clock: clk,
	}
	if err := pool.QueryRow(t.Context(), "INSERT INTO agents (name) VALUES ('budget-test') RETURNING id::text").Scan(&f.agentID); err != nil {
		t.Fatalf("insert budget test agent: %v", err)
	}
	return f
}

func (f budgetFixture) fund(t *testing.T, amount money.Amount) {
	t.Helper()
	ctx := t.Context()
	if err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
		return f.repo.Fund(ctx, tx, f.agentID, amount)
	}); err != nil {
		t.Fatalf("fund agent: %v", err)
	}
}

func (f budgetFixture) payments(t *testing.T, count int, amount money.Amount) []string {
	t.Helper()
	const query = `
INSERT INTO payments (agent_id, service_id, idempotency_key, state, request, amount, network, asset, pay_to, payer)
SELECT $1, s.id, gen_random_uuid()::text, 'CREATED', '{}', $2, s.network, s.asset, s.pay_to, s.pay_to
FROM services s CROSS JOIN generate_series(1, $3::int)
WHERE s.gateway_path = '/paid/market-data'
RETURNING id::text`
	rows, err := f.pool.Query(t.Context(), query, f.agentID, int64(amount), count)
	if err != nil {
		t.Fatalf("insert payments: %v", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(ids) != count {
		t.Fatalf("seed payments: got %d IDs, err %v, want %d IDs", len(ids), err, count)
	}
	return ids
}

// requireClean checks INV-1 through INV-3 and verifies the number of committed movements.
func (f budgetFixture) requireClean(t *testing.T, want counters, wantEntries int) {
	t.Helper()
	ctx := t.Context()
	var got counters
	if err := f.pool.QueryRow(ctx, "SELECT limit_amount, reserved, spent FROM budgets WHERE agent_id = $1", f.agentID).
		Scan(&got.limit, &got.reserved, &got.spent); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("budget counters = %+v, want %+v", got, want)
	}
	if got.limit < 0 || got.reserved < 0 || got.spent < 0 || got.spent > got.limit || got.reserved > got.limit-got.spent {
		t.Fatalf("INV-3 violated: %+v", got)
	}
	available := got.limit - got.spent - got.reserved
	for suffix, expected := range map[string]money.Amount{"available": available, "reserved": got.reserved, "spent": got.spent} {
		balance, err := f.journal.Balance(ctx, "agent:"+f.agentID+":"+suffix)
		if err != nil || balance != expected {
			t.Errorf("INV-2: %s ledger balance = %d, err %v, want %d", suffix, balance, err, expected)
		}
	}

	var entries, unbalanced int
	const audit = `
SELECT count(*), count(*) FILTER (WHERE total <> 0 OR legs < 2)
FROM (
  SELECT e.id, COALESCE(SUM(p.amount), 0) AS total, COUNT(p.id) AS legs
  FROM journal_entries e LEFT JOIN postings p ON p.entry_id = e.id
  GROUP BY e.id
) entries`
	if err := f.pool.QueryRow(ctx, audit).Scan(&entries, &unbalanced); err != nil {
		t.Fatal(err)
	}
	if unbalanced != 0 || entries != wantEntries {
		t.Errorf("INV-1: %d unbalanced entries, %d total, want 0 unbalanced and %d total", unbalanced, entries, wantEntries)
	}
}
