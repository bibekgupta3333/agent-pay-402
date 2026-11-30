package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
)

// ScheduleReconciliation makes an UNKNOWN payment due within the consumer's
// deduplication transaction. RPC remains in the independent reconciler.
func ScheduleReconciliation(ctx context.Context, tx pgx.Tx, event Event) error {
	var payload struct {
		PaymentID string `json:"payment_id"`
	}
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return fmt.Errorf("decode reconciliation event: %w", err)
	}
	if !ids.Valid(payload.PaymentID) {
		return errors.New("reconciliation event has no valid payment id")
	}
	_, err := tx.Exec(ctx, `
UPDATE payments SET recon_next_check_at = NULL, version = version + 1
WHERE id = $1 AND state = 'UNKNOWN' AND recon_next_check_at IS NOT NULL`, payload.PaymentID)
	if err != nil {
		return fmt.Errorf("schedule payment reconciliation: %w", err)
	}
	return nil
}

// RefreshPaymentStats recomputes a summary from authoritative rows, so late
// event deliveries do not overwrite it with an older payment state.
func RefreshPaymentStats(ctx context.Context, tx pgx.Tx, _ Event) error {
	// Serialize refreshes before reading the aggregate, including first use.
	if _, err := tx.Exec(ctx, `
INSERT INTO payment_event_stats (singleton, snapshot) VALUES (TRUE, '{}')
ON CONFLICT (singleton) DO NOTHING`); err != nil {
		return fmt.Errorf("initialize payment event stats: %w", err)
	}
	var locked bool
	if err := tx.QueryRow(ctx, "SELECT singleton FROM payment_event_stats WHERE singleton FOR UPDATE").Scan(&locked); err != nil {
		return fmt.Errorf("lock payment event stats: %w", err)
	}
	_, err := tx.Exec(ctx, `
UPDATE payment_event_stats
SET snapshot = (
    SELECT jsonb_build_object(
        'payment_counts', COALESCE(jsonb_object_agg(state, payments), '{}'::jsonb),
        'settled_amount', COALESCE(sum(amount) FILTER (WHERE state = 'SETTLED'), 0)::text
    )
    FROM (SELECT state, count(*) AS payments, sum(amount) AS amount FROM payments GROUP BY state) counts
), refreshed_at = statement_timestamp()
WHERE singleton`)
	if err != nil {
		return fmt.Errorf("refresh payment event stats: %w", err)
	}
	return nil
}
