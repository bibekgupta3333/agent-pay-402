//go:build integration

package store

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

const insertTestPayment = `
		WITH agent AS (INSERT INTO agents (name) VALUES ('Transition test') RETURNING id)
		INSERT INTO payments
			(agent_id, service_id, idempotency_key, state, request, amount, network, asset, pay_to, payer)
		SELECT agent.id, services.id, 'transition-test', $1, '{"method":"GET"}',
			services.price, services.network, services.asset, services.pay_to,
			'0x0000000000000000000000000000000000000001'
		FROM agent CROSS JOIN services WHERE services.gateway_path = '/paid/market-data'
		RETURNING payments.id::text`

func TestApproveAndReserveMovesStateBudgetAndLedgerTogether(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	if _, err := NewMigrator(pool, migrations.FS, nil).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var id, agentID string
	if err := pool.QueryRow(ctx, insertTestPayment, payment.StateCreated).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT agent_id FROM payments WHERE id = $1", id).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	db := New(pool)
	journal := ledger.New(pool)
	budgets := budget.New(journal, clock.System{})
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		for _, step := range []struct {
			from    payment.State
			version int
			event   payment.Event
		}{
			{payment.StateCreated, 1, payment.EventPolicyAllow},
			{payment.StateApproved, 2, payment.EventReserve},
		} {
			if _, err := Transition(ctx, tx, id, step.from, step.version, step.event); !errors.Is(err, ErrReservationTransition) {
				t.Fatalf("standalone %s: %v", step.event, err)
			}
		}
		err := ApproveAndReserve(ctx, tx, budgets, id, 1)
		if !errors.Is(err, budget.ErrInsufficientBudget) {
			t.Fatalf("unfunded reserve: %v", err)
		}
		// Commit the parent transaction to prove the function rolled back its own changes.
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var state payment.State
	var history int
	if err := pool.QueryRow(ctx,
		"SELECT state, (SELECT count(*) FROM payment_events WHERE payment_id = $1) FROM payments WHERE id = $1",
		id).Scan(&state, &history); err != nil || state != payment.StateCreated || history != 0 {
		t.Fatalf("failed reserve left state %s, events %d, error %v", state, history, err)
	}
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		if err := budgets.Fund(ctx, tx, agentID, money.USDC); err != nil {
			return err
		}
		return ApproveAndReserve(ctx, tx, budgets, id, 1)
	}); err != nil {
		t.Fatal(err)
	}
	var reserved, amount int64
	const query = `SELECT p.state, p.amount, b.reserved,
		(SELECT count(*) FROM payment_events WHERE payment_id = p.id)
		FROM payments p JOIN budgets b ON b.agent_id = p.agent_id WHERE p.id = $1`
	if err := pool.QueryRow(ctx, query, id).Scan(&state, &amount, &reserved, &history); err != nil {
		t.Fatal(err)
	}
	balance, err := journal.Balance(ctx, "agent:"+agentID+":reserved")
	if err != nil || state != payment.StateReserved || history != 2 || reserved != amount || balance != money.Amount(amount) {
		t.Fatalf("state=%s events=%d amount=%d reserved=%d balance=%d error=%v",
			state, history, amount, reserved, balance, err)
	}
}

func TestTransitionRejectsStaleState(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	if _, err := NewMigrator(pool, migrations.FS, nil).Migrate(ctx); err != nil {
		t.Fatalf("migrate payments: %v", err)
	}

	var id string
	if err := pool.QueryRow(ctx, insertTestPayment, payment.StateCreated).Scan(&id); err != nil {
		t.Fatalf("insert payment: %v", err)
	}

	db := New(pool)
	budgets := budget.New(ledger.New(pool), clock.System{})
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		var agentID string
		if err := tx.QueryRow(ctx, "SELECT agent_id FROM payments WHERE id = $1", id).Scan(&agentID); err != nil {
			return err
		}
		if err := budgets.Fund(ctx, tx, agentID, money.USDC); err != nil {
			return err
		}
		return ApproveAndReserve(ctx, tx, budgets, id, 1)
	}); err != nil {
		t.Fatalf("commit approval and reservation: %v", err)
	}

	for _, tc := range []struct {
		name    string
		from    payment.State
		version int
		event   payment.Event
		wantErr error
	}{
		{"losing writer", payment.StateCreated, 1, payment.EventPolicyDeny, ErrStalePaymentState},
		{"state mismatch only", payment.StateCreated, 3, payment.EventPolicyDeny, ErrStalePaymentState},
		{"version mismatch only", payment.StateReserved, 2, payment.EventAbandon, ErrStalePaymentState},
		{"illegal event", payment.StateReserved, 3, payment.EventSubmit, payment.ErrIllegalTransition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			err := db.WithTx(ctx, func(tx pgx.Tx) error {
				_, err := Transition(ctx, tx, id, tc.from, tc.version, tc.event)
				return err
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Transition error = %v, want %v", err, tc.wantErr)
			}
		})
	}

	abort := errors.New("abort payment transaction")
	err := db.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := Transition(ctx, tx, id, payment.StateReserved, 3, payment.EventAbandon); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatalf("rollback after transition: got %v, want %v", err, abort)
	}

	var state payment.State
	var version int
	if err := pool.QueryRow(ctx, "SELECT state, version FROM payments WHERE id = $1", id).Scan(&state, &version); err != nil {
		t.Fatalf("read payment: %v", err)
	}
	if state != payment.StateReserved || version != 3 {
		t.Fatalf("payment = %q at version %d, want RESERVED at version 3", state, version)
	}

	type transitionEvent struct {
		From, To payment.State
		Event    payment.Event
	}
	const history = `SELECT from_state, to_state, event FROM payment_events WHERE payment_id = $1 ORDER BY id`
	rows, err := pool.Query(ctx, history, id)
	if err != nil {
		t.Fatalf("read payment history: %v", err)
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[transitionEvent])
	if err != nil {
		t.Fatalf("scan payment history: %v", err)
	}
	wantEvents := []transitionEvent{
		{payment.StateCreated, payment.StateApproved, payment.EventPolicyAllow},
		{payment.StateApproved, payment.StateReserved, payment.EventReserve},
	}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("payment history = %v, want %v", events, wantEvents)
	}

	for _, sql := range []string{
		"UPDATE payment_events SET note = 'changed'",
		"DELETE FROM payment_events",
		"TRUNCATE payment_events",
	} {
		_, err := pool.Exec(ctx, sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23001" { // restrict_violation
			t.Errorf("%s returned %v, want restrict_violation", sql, err)
		}
	}
}

func TestPaymentsCannotCommitApproved(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	if _, err := NewMigrator(pool, migrations.FS, nil).Migrate(ctx); err != nil {
		t.Fatalf("migrate payments: %v", err)
	}
	db := New(pool)

	err := db.WithTx(ctx, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, insertTestPayment, payment.StateApproved).Scan(&id); err != nil {
			t.Fatalf("insert before commit: %v", err)
		}
		return nil
	})
	requireApprovedCommitViolation(t, err)

	var id string
	if err := pool.QueryRow(ctx, insertTestPayment, payment.StateCreated).Scan(&id); err != nil {
		t.Fatalf("insert payment after rejected commit: %v", err)
	}
	err = db.WithTx(ctx, func(tx pgx.Tx) error {
		// Exercise the deferred APPROVED invariant after the migration's writer fence.
		if _, err := tx.Exec(ctx, setPolicyApproval, id); err != nil {
			return err
		}
		if _, err := transition(ctx, tx, id, payment.StateCreated, 1, payment.EventPolicyAllow); err != nil {
			t.Fatalf("approve before commit: %v", err)
		}
		return nil
	})
	requireApprovedCommitViolation(t, err)

	var state payment.State
	var version, events int
	const query = `SELECT state, version, (SELECT count(*) FROM payment_events WHERE payment_id = $1)
		FROM payments WHERE id = $1`
	if err := pool.QueryRow(ctx, query, id).Scan(&state, &version, &events); err != nil {
		t.Fatalf("read payment after rejected approval: %v", err)
	}
	if state != payment.StateCreated || version != 1 || events != 0 {
		t.Fatalf("payment = %q at version %d with %d events, want CREATED at version 1 with no events",
			state, version, events)
	}
}

func requireApprovedCommitViolation(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "payments_no_committed_approved" {
		t.Fatalf("commit returned %v, want payments_no_committed_approved check violation", err)
	}
}
