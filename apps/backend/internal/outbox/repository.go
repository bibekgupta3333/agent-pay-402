package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

// EventType identifies the payment outcome carried by an outbox event.
type EventType string

const (
	PaymentSettled EventType = "payment.settled"
	PaymentFailed  EventType = "payment.failed"
	PaymentDenied  EventType = "payment.denied"
	PaymentUnknown EventType = "payment.unknown"
)

// Event holds the ID and payload frozen by the payment transaction.
type Event struct {
	ID        string
	Type      EventType
	PaymentID string
	Payload   json.RawMessage
	CreatedAt time.Time
}

// Claim identifies one leased delivery attempt for an event.
type Claim struct {
	Event
	ClaimedBy       string
	ClaimedUntil    time.Time
	PublishAttempts int
}

const (
	// ClaimLease is the time a failed or interrupted relay can hold an event (D-25).
	ClaimLease = 30 * time.Second
	// MaxClaimBatch bounds the number of rows locked in a claim transaction.
	MaxClaimBatch = 100
)

// ErrClaimLost means the supplied attempt no longer owns an unpublished event.
var ErrClaimLost = errors.New("outbox claim lost")

// Repository writes events and manages the relay's durable claims.
type Repository struct {
	pool *pgxpool.Pool
}

// New creates a repository over a caller-owned pool.
func New(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// Insert writes an event through the caller's payment transaction (D-25).
func (r *Repository) Insert(ctx context.Context, tx pgx.Tx, event Event) error {
	const query = `
INSERT INTO outbox_events (id, type, payment_id, payload, created_at)
VALUES ($1, $2, $3, $4, $5)`
	if _, err := tx.Exec(ctx, query, event.ID, string(event.Type), event.PaymentID, event.Payload, event.CreatedAt); err != nil {
		return fmt.Errorf("insert outbox event %s: %w", event.ID, err)
	}
	return nil
}

// ClaimBatch leases up to limit unpublished events, oldest first. It returns
// only after the claim transaction commits, so publishing can happen outside it.
func (r *Repository) ClaimBatch(ctx context.Context, worker string, now time.Time, limit int) ([]Claim, error) {
	if strings.TrimSpace(worker) == "" {
		return nil, errors.New("outbox claim requires a worker name")
	}
	if limit < 1 || limit > MaxClaimBatch {
		return nil, fmt.Errorf("outbox claim limit must be between 1 and %d: %d", MaxClaimBatch, limit)
	}

	// Claim the selected rows while their locks are still held. The final sort
	// gives the relay the same order as the selection, including timestamp ties.
	const query = `
WITH candidates AS (
    SELECT id FROM outbox_events
    WHERE published_at IS NULL AND (claimed_until IS NULL OR claimed_until <= $2)
    ORDER BY created_at, id
    LIMIT $4 FOR UPDATE SKIP LOCKED
), leased AS (
    UPDATE outbox_events AS e
    SET claimed_by = $1, claimed_until = $3, publish_attempts = e.publish_attempts + 1
    FROM candidates WHERE e.id = candidates.id
    RETURNING e.id, e.type, e.payment_id, e.payload, e.created_at,
              e.claimed_by, e.claimed_until, e.publish_attempts
)
SELECT id::text, type, payment_id::text, payload, created_at,
       claimed_by, claimed_until, publish_attempts
FROM leased ORDER BY created_at, id`
	var claims []Claim
	err := store.New(r.pool).WithTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, worker, now, now.Add(ClaimLease), limit)
		if err != nil {
			return err
		}
		claims, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Claim, error) {
			var claim Claim
			err := row.Scan(&claim.ID, &claim.Type, &claim.PaymentID, &claim.Payload, &claim.CreatedAt,
				&claim.ClaimedBy, &claim.ClaimedUntil, &claim.PublishAttempts)
			return claim, err
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("claim outbox batch: %w", err)
	}
	return claims, nil
}

// MarkPublished records a broker acknowledgement and clears the claim.
func (r *Repository) MarkPublished(ctx context.Context, claim Claim, now time.Time) error {
	const query = `
UPDATE outbox_events
SET published_at = $4, claimed_by = NULL, claimed_until = NULL, last_error = NULL
WHERE id = $1 AND claimed_by = $2 AND publish_attempts = $3 AND published_at IS NULL`
	tag, err := r.pool.Exec(ctx, query, claim.ID, claim.ClaimedBy, claim.PublishAttempts, now)
	if err != nil {
		return fmt.Errorf("mark outbox event %s published: %w", claim.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mark outbox event %s published: %w", claim.ID, ErrClaimLost)
	}
	return nil
}

// RecordFailure releases a failed attempt for retry and leaves the event unpublished.
func (r *Repository) RecordFailure(ctx context.Context, claim Claim, reason string) error {
	const query = `
UPDATE outbox_events
SET claimed_by = NULL, claimed_until = NULL, last_error = $4
WHERE id = $1 AND claimed_by = $2 AND publish_attempts = $3 AND published_at IS NULL`
	tag, err := r.pool.Exec(ctx, query, claim.ID, claim.ClaimedBy, claim.PublishAttempts, reason)
	if err != nil {
		return fmt.Errorf("record outbox event %s failure: %w", claim.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("record outbox event %s failure: %w", claim.ID, ErrClaimLost)
	}
	return nil
}
