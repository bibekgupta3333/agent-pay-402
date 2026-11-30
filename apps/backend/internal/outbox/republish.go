package outbox

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const replayPageSize = 100

// RepublishSince resends previously acknowledged outbox events created at or
// after since. The upper bound is the acknowledgement time when replay starts.
// Replay preserves event IDs, payloads, and all outbox state. Unpublished rows
// remain the regular relay's responsibility. The count includes duplicate PubAcks.
func (r *Repository) RepublishSince(ctx context.Context, pub Publisher, since time.Time) (int, error) {
	var cutoff time.Time
	if err := r.pool.QueryRow(ctx, "SELECT statement_timestamp()").Scan(&cutoff); err != nil {
		return 0, fmt.Errorf("read replay cutoff: %w", err)
	}

	// PostgreSQL timestamps have microsecond precision. Round the lower bound up
	// so a fractional CLI timestamp never includes an older row.
	rounded := since.Truncate(time.Microsecond)
	if rounded.Before(since) {
		rounded = rounded.Add(time.Microsecond)
	}
	var cursor *string
	var acknowledged int
	for {
		events, err := r.replayPage(ctx, rounded, cutoff, cursor)
		if err != nil {
			return acknowledged, err
		}
		// The page query releases its connection before the first broker call.
		for _, event := range events {
			if err := ctx.Err(); err != nil {
				return acknowledged, err
			}
			if err := publishEvent(ctx, pub, event, publishTimeout); err != nil {
				return acknowledged, fmt.Errorf("republish event %s: %w", event.ID, err)
			}
			acknowledged++
		}
		if len(events) < replayPageSize {
			return acknowledged, nil
		}
		last := events[len(events)-1].ID
		cursor = &last
	}
}

func (r *Repository) replayPage(ctx context.Context, since, cutoff time.Time, cursor *string) ([]Event, error) {
	// Page on the primary key. Event effects may not depend on delivery order.
	const query = `
SELECT id::text, type, payment_id::text, payload, created_at
FROM outbox_events
WHERE created_at >= $1 AND published_at <= $2
  AND id >= COALESCE($3::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
  AND id IS DISTINCT FROM $3::uuid
ORDER BY id LIMIT $4`
	rows, err := r.pool.Query(ctx, query, since, cutoff, cursor, replayPageSize)
	if err != nil {
		return nil, fmt.Errorf("query replay page: %w", err)
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Event, error) {
		var event Event
		err := row.Scan(&event.ID, &event.Type, &event.PaymentID, &event.Payload, &event.CreatedAt)
		return event, err
	})
	if err != nil {
		return nil, fmt.Errorf("read replay page: %w", err)
	}
	return events, nil
}
