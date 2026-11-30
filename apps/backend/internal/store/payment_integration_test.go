//go:build integration

package store

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

func TestTransitionRejectsStaleState(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	if _, err := NewMigrator(pool, migrations.FS, nil).Migrate(ctx); err != nil {
		t.Fatalf("migrate payments: %v", err)
	}

	var id string
	const insertPayment = `
		WITH agent AS (INSERT INTO agents (name) VALUES ('Transition test') RETURNING id)
		INSERT INTO payments
			(agent_id, service_id, idempotency_key, state, request, amount, network, asset, pay_to, payer)
		SELECT agent.id, services.id, 'transition-test', 'CREATED', '{"method":"GET"}',
			services.price, services.network, services.asset, services.pay_to,
			'0x0000000000000000000000000000000000000001'
		FROM agent CROSS JOIN services WHERE services.gateway_path = '/paid/market-data'
		RETURNING payments.id::text`
	if err := pool.QueryRow(ctx, insertPayment).Scan(&id); err != nil {
		t.Fatalf("insert payment: %v", err)
	}

	db := New(pool)
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		next, err := Transition(ctx, tx, id, payment.StateCreated, 1, payment.EventPolicyAllow)
		if err == nil && next != payment.StateApproved {
			t.Errorf("winning transition = %q, want APPROVED", next)
		}
		return err
	}); err != nil {
		t.Fatalf("commit winning transition: %v", err)
	}

	for _, tc := range []struct {
		name    string
		from    payment.State
		version int
		event   payment.Event
		wantErr error
	}{
		{"losing writer", payment.StateCreated, 1, payment.EventPolicyDeny, ErrStalePaymentState},
		{"state mismatch only", payment.StateCreated, 2, payment.EventPolicyDeny, ErrStalePaymentState},
		{"version mismatch only", payment.StateApproved, 1, payment.EventReserve, ErrStalePaymentState},
		{"illegal event", payment.StateApproved, 2, payment.EventSubmit, payment.ErrIllegalTransition},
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
		if _, err := Transition(ctx, tx, id, payment.StateApproved, 2, payment.EventReserve); err != nil {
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
	if state != payment.StateApproved || version != 2 {
		t.Fatalf("payment = %q at version %d, want APPROVED at version 2", state, version)
	}

	var from, to payment.State
	var event payment.Event
	var count int
	const history = `SELECT from_state, to_state, event, count(*) OVER ()
		FROM payment_events WHERE payment_id = $1 ORDER BY id LIMIT 1`
	if err := pool.QueryRow(ctx, history, id).Scan(&from, &to, &event, &count); err != nil {
		t.Fatalf("read payment history: %v", err)
	}
	if count != 1 || from != payment.StateCreated || to != payment.StateApproved || event != payment.EventPolicyAllow {
		t.Fatalf("history = %d rows, first (%q, %q, %q), want one CREATED to APPROVED policy_allow", count, from, to, event)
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
