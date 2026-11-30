package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

// ErrStalePaymentState means the payment no longer matches the expected state and version.
var ErrStalePaymentState = errors.New("store: stale payment state")

// Transition applies event to the expected state and version and records its history in tx.
// D-14: callers commit tx before performing the side effect enabled by the transition.
func Transition(ctx context.Context, tx pgx.Tx, id string, from payment.State, version int, event payment.Event) (payment.State, error) {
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
