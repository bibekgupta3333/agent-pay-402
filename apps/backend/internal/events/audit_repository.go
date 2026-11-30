package events

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

// AuditRepository persists consumer outcomes, audit events and dead letters in Postgres.
type AuditRepository struct {
	db *store.Store
}

// NewAuditRepository uses a caller-owned store.
func NewAuditRepository(db *store.Store) *AuditRepository { return &AuditRepository{db: db} }

var _ ConsumerStore = (*AuditRepository)(nil)

// Process commits the deduplication row with the effect. Redeliveries of an
// already processed or dead-lettered event skip the effect.
func (r *AuditRepository) Process(ctx context.Context, consumer string, event Event, effect Effect) error {
	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		key := "event/" + event.ID
		if err := lockOutcome(ctx, tx, consumer, key); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
INSERT INTO processed_events (consumer, event_id)
SELECT $1, $2::text::uuid
WHERE NOT EXISTS (SELECT 1 FROM event_dead_letters WHERE consumer = $1 AND delivery_key = $3)
ON CONFLICT (consumer, event_id) DO NOTHING`, consumer, event.ID, key)
		if err != nil {
			return fmt.Errorf("record processed event: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return effect(ctx, tx, event)
	})
}

// RecordEvent is the Effect for the durable audit sink.
func (r *AuditRepository) RecordEvent(ctx context.Context, tx pgx.Tx, event Event) error {
	_, err := tx.Exec(ctx, `
INSERT INTO audit_sink_events (event_id, subject, payload)
VALUES ($1, $2, $3) ON CONFLICT (event_id) DO NOTHING`, event.ID, event.Subject, event.Payload)
	if err != nil {
		return fmt.Errorf("insert audit sink event: %w", err)
	}
	return nil
}

// DeadLetter inserts the first failure for a consumer and event. A late
// exhaustion advisory for an already committed effect is ignored.
func (r *AuditRepository) DeadLetter(ctx context.Context, d Delivery, reason string) error {
	var eventID *string
	var key string
	switch {
	case ids.Valid(d.ID):
		eventID = &d.ID
		key = "event/" + d.ID
	case !d.StoredAt.IsZero():
		key = fmt.Sprintf("message/%d/%d", d.Sequence, d.StoredAt.UnixNano())
	default:
		key = "advisory/" + d.AdvisoryID
	}
	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		if err := lockOutcome(ctx, tx, d.Consumer, key); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
INSERT INTO event_dead_letters
    (consumer, delivery_key, event_id, stream, stream_sequence, deliveries, subject, payload, reason)
SELECT $1, $2, $3, $4, $5::text::numeric, $6::text::numeric, NULLIF($7, ''), $8, $9
WHERE NOT EXISTS (SELECT 1 FROM processed_events WHERE consumer = $1 AND event_id = $3)
ON CONFLICT (consumer, delivery_key) DO NOTHING`, d.Consumer, key, eventID, StreamName,
			strconv.FormatUint(d.Sequence, 10), strconv.FormatUint(d.Attempts, 10), d.Subject, d.Payload, reason)
		if err != nil {
			return fmt.Errorf("insert event dead letter: %w", err)
		}
		return nil
	})
}

func lockOutcome(ctx context.Context, tx pgx.Tx, consumer, key string) error {
	// A timeout can produce an advisory while a prior delivery is committing.
	// Serialize the two outcomes using the same per-consumer event key.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", consumer+"/"+key); err != nil {
		return fmt.Errorf("lock consumer event outcome: %w", err)
	}
	return nil
}
