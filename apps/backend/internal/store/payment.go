package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

// ErrStalePaymentState means the payment no longer matches the expected state and version.
var ErrStalePaymentState = errors.New("store: stale payment state")

// ErrReservationTransition means the caller must use ApproveAndReserve.
var ErrReservationTransition = errors.New("store: approval and reservation require a budget hold")

// setPolicyApproval scopes the migration's compatibility marker to the transaction.
const setPolicyApproval = "SELECT set_config('agentpay.policy_approval_payment', $1, true)"

// ApproveAndReserve records both transitions and the budget hold in one transaction.
// The purchase caller must evaluate spending policy in tx before calling this function.
// If reserving fails, the savepoint restores CREATED so the caller can record a denial.
func ApproveAndReserve(ctx context.Context, tx pgx.Tx, budgets *budget.Repository, id string, version int) error {
	return pgx.BeginFunc(ctx, tx, func(reservationTx pgx.Tx) error {
		// Migration 0014 uses this payment-scoped marker to fence older writers.
		if _, err := reservationTx.Exec(ctx, setPolicyApproval, id); err != nil {
			return fmt.Errorf("mark policy-aware reservation: %w", err)
		}
		if _, err := transition(ctx, reservationTx, id, payment.StateCreated, version, payment.EventPolicyAllow); err != nil {
			return err
		}
		var agentID string
		var amount int64
		if err := reservationTx.QueryRow(ctx, "SELECT agent_id, amount FROM payments WHERE id = $1", id).Scan(&agentID, &amount); err != nil {
			return fmt.Errorf("load payment reservation details: %w", err)
		}
		if err := budgets.Reserve(ctx, reservationTx, id, agentID, money.Amount(amount)); err != nil {
			return err
		}
		if _, err := transition(ctx, reservationTx, id, payment.StateApproved, version+1, payment.EventReserve); err != nil {
			return err
		}
		if _, err := reservationTx.Exec(ctx, setPolicyApproval, ""); err != nil {
			return fmt.Errorf("clear policy-aware reservation marker: %w", err)
		}
		return nil
	})
}

// Transition applies event to the expected state and version and records its history in tx.
// D-13: use ApproveAndReserve to approve or reserve a payment.
// D-14: callers commit tx before performing the side effect enabled by the transition.
func Transition(ctx context.Context, tx pgx.Tx, id string, from payment.State, version int, event payment.Event) (payment.State, error) {
	if event == payment.EventPolicyAllow || event == payment.EventReserve {
		return "", ErrReservationTransition
	}
	return transition(ctx, tx, id, from, version, event)
}

func transition(ctx context.Context, tx pgx.Tx, id string, from payment.State, version int, event payment.Event) (payment.State, error) {
	next, err := payment.Next(from, event)
	if err != nil {
		return "", fmt.Errorf("transition payment %s: %w", id, err)
	}

	const query = `
		WITH moved AS (
			UPDATE payments
			SET state = $2, version = version + 1, updated_at = statement_timestamp()
			WHERE id = $1 AND state = $3 AND version = $4
			RETURNING id, updated_at
		)
		INSERT INTO payment_events (payment_id, from_state, to_state, event, created_at)
		SELECT id, $3, $2, $5, updated_at FROM moved`
	tag, err := tx.Exec(ctx, query, id, next, from, version, event)
	if err != nil {
		return "", fmt.Errorf("persist transition for payment %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return "", fmt.Errorf("payment %s at %s version %d: %w", id, from, version, ErrStalePaymentState)
	}
	return next, nil
}
