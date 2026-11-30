package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

const (
	leaseDuration = time.Minute
	retention     = 7 * 24 * time.Hour
)

var (
	ErrConflict         = errors.New("idempotency: key used for a different request")
	ErrInProgress       = errors.New("idempotency: request in progress")
	ErrClaimNotWritable = errors.New("idempotency: claim cannot be updated")
)

// Response is the stored HTTP status and exact JSON body.
type Response struct {
	StatusCode int
	Body       json.RawMessage
}

// Claim carries either a lease, a stored response, or RetryAfter with ErrInProgress.
// PaymentID is empty for operations without an associated payment.
type Claim struct {
	LeaseToken string
	PaymentID  string
	Replay     *Response
	RetryAfter time.Duration
}

// RecoveryKey identifies a payment whose lease can be acquired by a worker.
type RecoveryKey struct {
	AgentID string
	Key     string
	Hash    [sha256.Size]byte
}

// Repository manages durable idempotency keys (D-15).
type Repository struct {
	db    *store.Store
	clock clock.Clock
}

func New(db *store.Store, c clock.Clock) *Repository {
	return &Repository{db: db, clock: c}
}

// Begin acquires a durable lease, replays a completed request, or reports a conflict.
func (r *Repository) Begin(ctx context.Context, agentID, key string, hash [sha256.Size]byte) (Claim, error) {
	var claim Claim
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var err error
		claim, err = r.begin(ctx, tx, agentID, key, hash)
		return err
	})
	if err != nil && !errors.Is(err, ErrInProgress) {
		return Claim{}, err
	}
	return claim, err
}

func (r *Repository) begin(ctx context.Context, tx pgx.Tx, agentID, key string, hash [sha256.Size]byte) (Claim, error) {
	const insert = `
		INSERT INTO idempotency_keys (agent_id, key, request_hash, status, lease_token,
		                              locked_until, created_at, expires_at)
		VALUES ($1, $2, $3, 'in_progress', gen_random_uuid(), $4, $5, $6)
		ON CONFLICT (agent_id, key) DO NOTHING
		RETURNING lease_token::text`
	const read = `
		SELECT request_hash, status, COALESCE(payment_id::text, ''), locked_until, status_code, response::text
		FROM idempotency_keys WHERE agent_id = $1 AND key = $2 FOR UPDATE`
	const takeOver = `
		UPDATE idempotency_keys SET lease_token = gen_random_uuid(), locked_until = $3
		WHERE agent_id = $1 AND key = $2 RETURNING lease_token::text`

	for {
		now := r.clock.Now()
		var claim Claim
		err := tx.QueryRow(ctx, insert, agentID, key, hash[:], now.Add(leaseDuration), now, now.Add(retention)).
			Scan(&claim.LeaseToken)
		if err == nil {
			return claim, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Claim{}, fmt.Errorf("insert idempotency key: %w", err)
		}

		var (
			storedHash  []byte
			status      string
			lockedUntil *time.Time
			code        *int
			body        *string
		)
		err = tx.QueryRow(ctx, read, agentID, key).Scan(&storedHash, &status, &claim.PaymentID, &lockedUntil, &code, &body)
		if errors.Is(err, pgx.ErrNoRows) {
			// The expiry purge removed the completed key between the insert and read.
			continue
		}
		if err != nil {
			return Claim{}, fmt.Errorf("read idempotency key: %w", err)
		}
		if !bytes.Equal(storedHash, hash[:]) {
			return Claim{}, ErrConflict
		}
		if status == "completed" {
			claim.Replay = &Response{StatusCode: *code, Body: json.RawMessage(*body)}
			return claim, nil
		}

		now = r.clock.Now()
		if remaining := lockedUntil.Sub(now); remaining > 0 {
			retryAfter := ((remaining-1)/time.Second + 1) * time.Second
			return Claim{PaymentID: claim.PaymentID, RetryAfter: retryAfter}, ErrInProgress
		}
		if err := tx.QueryRow(ctx, takeOver, agentID, key, now.Add(leaseDuration)).Scan(&claim.LeaseToken); err != nil {
			return Claim{}, fmt.Errorf("renew idempotency lease: %w", err)
		}
		return claim, nil
	}
}

// ReleaseUnattached lets a client retry a request that failed before a payment existed.
func (r *Repository) ReleaseUnattached(ctx context.Context, agentID, key, token string) error {
	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			DELETE FROM idempotency_keys
			WHERE agent_id = $1 AND key = $2 AND lease_token = $3
			  AND status = 'in_progress' AND payment_id IS NULL`, agentID, key, token)
		if err != nil {
			return fmt.Errorf("release unattached idempotency claim: %w", err)
		}
		return nil
	})
}

// AttachPayment links a claim to its payment in the transaction that creates the payment.
// The active lease can attach the same payment again, which makes this safe to retry.
func (r *Repository) AttachPayment(ctx context.Context, tx pgx.Tx, agentID, key, token, paymentID string) error {
	const query = `
		UPDATE idempotency_keys AS k SET payment_id = $4
		WHERE k.agent_id = $1 AND k.key = $2 AND k.lease_token = $3 AND k.status = 'in_progress'
		  AND (k.payment_id IS NULL OR k.payment_id = $4)
		  AND EXISTS (SELECT 1 FROM payments AS p WHERE p.id = $4
		              AND p.agent_id = k.agent_id AND p.idempotency_key = k.key)`
	tag, err := tx.Exec(ctx, query, agentID, key, token, paymentID)
	if err != nil {
		return fmt.Errorf("attach idempotency payment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrClaimNotWritable
	}
	return nil
}

// HoldSubmission fences the signed send on the current lease owner. Extending
// the lease in the submission transaction keeps recovery from racing the send.
func (r *Repository) HoldSubmission(ctx context.Context, tx pgx.Tx, agentID, key, token, paymentID string) error {
	const query = `
		UPDATE idempotency_keys SET locked_until = $6
		WHERE agent_id = $1 AND key = $2 AND lease_token = $3 AND payment_id = $4
		  AND status = 'in_progress' AND locked_until > $5`
	now := r.clock.Now()
	tag, err := tx.Exec(ctx, query, agentID, key, token, paymentID, now, now.Add(leaseDuration))
	if err != nil {
		return fmt.Errorf("fence purchase submission: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrClaimNotWritable
	}
	return nil
}

// Complete stores a reply using the current lease. For a payment, the caller uses
// the same transaction as the terminal transition and rolls it back on error.
func (r *Repository) Complete(ctx context.Context, tx pgx.Tx, agentID, key, token string, response Response) error {
	const query = `
		UPDATE idempotency_keys AS k
		SET status = 'completed', status_code = $4, response = $5, lease_token = NULL, locked_until = NULL
		WHERE k.agent_id = $1 AND k.key = $2 AND k.lease_token = $3 AND k.status = 'in_progress'
		  AND (k.payment_id IS NULL OR EXISTS (
		       SELECT 1 FROM payments AS p WHERE p.id = k.payment_id
		         AND p.state IN ('DENIED', 'SETTLED', 'FAILED')))`
	tag, err := tx.Exec(ctx, query, agentID, key, token, response.StatusCode, response.Body)
	if err != nil {
		return fmt.Errorf("complete idempotency key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrClaimNotWritable
	}
	return nil
}

// CompleteReconciledPayment records the terminal reply for an attached payment
// in the transaction that resolved it. A reconciler owns the payment transition,
// so completion does not depend on the request lease. Missing, unattached, or
// already completed claims are left alone.
func CompleteReconciledPayment(ctx context.Context, tx pgx.Tx, paymentID string, completedAt time.Time, response Response) error {
	const query = `
		UPDATE idempotency_keys AS k
		SET status = 'completed', status_code = $2, response = $3,
		    lease_token = NULL, locked_until = NULL,
		    expires_at = GREATEST(k.expires_at, $4)
		FROM payments AS p
		WHERE p.id = $1 AND p.state IN ('SETTLED', 'FAILED')
		  AND k.agent_id = p.agent_id AND k.key = p.idempotency_key
		  AND k.payment_id = p.id AND k.status = 'in_progress'`
	if _, err := tx.Exec(ctx, query, paymentID, response.StatusCode, response.Body, completedAt.Add(retention)); err != nil {
		return fmt.Errorf("complete reconciled payment claim: %w", err)
	}
	return nil
}

// PurgeExpired deletes completed keys at or past their retention deadline and
// returns the number deleted. In-progress claims remain available for recovery.
func (r *Repository) PurgeExpired(ctx context.Context) (int64, error) {
	const query = `
		DELETE FROM idempotency_keys AS k
		WHERE k.status = 'completed' AND k.expires_at <= $1
		  AND (k.payment_id IS NULL OR EXISTS (
		       SELECT 1 FROM payments AS p WHERE p.id = k.payment_id
		         AND p.state IN ('DENIED', 'SETTLED', 'FAILED')))`
	var deleted int64
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, query, r.clock.Now())
		if err != nil {
			return fmt.Errorf("purge expired idempotency keys: %w", err)
		}
		deleted = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// Recoverable lists expired leases with work that can still advance. Begin
// arbitrates the actual lease acquisition with other workers and API retries.
func (r *Repository) Recoverable(ctx context.Context, limit int) ([]RecoveryKey, error) {
	var keys []RecoveryKey
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT k.agent_id, k.key, k.request_hash
			FROM idempotency_keys k JOIN payments p ON p.id = k.payment_id
			WHERE k.status = 'in_progress' AND k.locked_until <= $1
			  AND p.state IN ('CREATED','RESERVED','SIGNED','SUBMITTED')
			ORDER BY k.locked_until, k.agent_id, k.key LIMIT $2`, r.clock.Now(), limit)
		if err != nil {
			return fmt.Errorf("list recoverable payments: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var key RecoveryKey
			var hash []byte
			if err := rows.Scan(&key.AgentID, &key.Key, &hash); err != nil {
				return err
			}
			if len(hash) != len(key.Hash) {
				return errors.New("idempotency: invalid stored request hash")
			}
			copy(key.Hash[:], hash)
			keys = append(keys, key)
		}
		return rows.Err()
	})
	return keys, err
}
