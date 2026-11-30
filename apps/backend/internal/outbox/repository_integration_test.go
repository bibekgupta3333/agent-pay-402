//go:build integration

package outbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const (
	testAgentID   = "0193a0b0-0000-7000-8000-000000000101"
	testPaymentID = "0193a0b0-0000-7000-8000-000000000102"
	testEventID   = "0193a0b0-0000-7000-8000-000000000103"
)

func TestOutboxSameTransaction(t *testing.T) {
	pool := storetest.MigratedDB(t)
	seedPayment(t, pool)
	ctx := t.Context()
	repo := outbox.New(pool)
	db := store.New(pool)
	now := time.Unix(1_800_000_000, 0).UTC()
	rollback := errors.New("roll back payment and outbox")

	transition := func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE payments SET state = 'DENIED', updated_at = $2 WHERE id = $1", testPaymentID, now)
		return err
	}
	assertState := func(wantState string, wantEvents int) {
		t.Helper()
		var state string
		var count int
		if err := pool.QueryRow(ctx, `
SELECT state, (SELECT count(*) FROM outbox_events WHERE payment_id = $1)
FROM payments WHERE id = $1`, testPaymentID).Scan(&state, &count); err != nil {
			t.Fatal(err)
		}
		if state != wantState || count != wantEvents {
			t.Fatalf("payment state and event count = %s, %d; want %s, %d", state, count, wantState, wantEvents)
		}
	}
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		if err := transition(tx); err != nil {
			return err
		}
		var written bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM outbox_events WHERE payment_id = $1)", testPaymentID).Scan(&written); err != nil {
			return err
		}
		if !written {
			return errors.New("payment transaction cannot see its own event")
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rolled-back transition: %v", err)
	}
	assertState("CREATED", 0)

	if err := db.WithTx(ctx, transition); err != nil {
		t.Fatalf("commit transition: %v", err)
	}
	assertState("DENIED", 1)
	claims := claimBatch(t, repo, "relay", now, 1)
	if len(claims) != 1 {
		t.Fatalf("claim after commit: got %d events, want 1", len(claims))
	}
	got := claims[0].Event
	var payload struct {
		EventID string `json:"event_id"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal(got.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if got.ID == "" || payload.EventID != got.ID || payload.State != "DENIED" ||
		got.PaymentID != testPaymentID || got.Type != outbox.PaymentDenied || !got.CreatedAt.Equal(now) {
		t.Fatalf("claimed event = %+v, payload = %s", got, got.Payload)
	}
}

func TestTwoRelaysNeverDoubleClaim(t *testing.T) {
	const eventCount = 1000
	pool := storetest.MigratedDB(t)
	seedPayment(t, pool)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	repo := outbox.New(pool)
	now := time.Unix(1_800_000_000, 0).UTC()
	if _, err := pool.Exec(ctx, `
INSERT INTO outbox_events (id, type, payment_id, payload, created_at)
SELECT gen_random_uuid(), 'payment.denied', $1, '{}', $2::timestamptz + (i / 2) * interval '1 millisecond'
FROM generate_series(1, $3) AS i`, testPaymentID, now, eventCount); err != nil {
		t.Fatal(err)
	}

	locked, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = locked.Rollback(context.WithoutCancel(ctx)) }()
	var oldest string
	if err := locked.QueryRow(ctx, `
SELECT id::text FROM outbox_events ORDER BY created_at, id LIMIT 1 FOR UPDATE`).Scan(&oldest); err != nil {
		t.Fatal(err)
	}

	seen := make(map[string]struct{}, eventCount)
	workers := []string{"relay-a", "relay-b"}
	type result struct {
		claims []outbox.Claim
		err    error
	}
	for range 10 {
		var group sync.WaitGroup
		var results [2]result
		for i, worker := range workers {
			group.Go(func() {
				claims, err := repo.ClaimBatch(ctx, worker, now, 50)
				results[i] = result{claims, err}
			})
		}
		group.Wait()

		for i, res := range results {
			if res.err != nil {
				t.Fatalf("%s claim: %v", workers[i], res.err)
			}
			if len(res.claims) < 49 || len(res.claims) > 50 {
				t.Fatalf("%s batch length = %d, want 49 or 50", workers[i], len(res.claims))
			}
			for j, claim := range res.claims {
				if _, exists := seen[claim.ID]; exists {
					t.Fatalf("event %s was claimed twice", claim.ID)
				}
				if claim.ID == oldest || claim.ClaimedBy != workers[i] || claim.PublishAttempts != 1 {
					t.Fatalf("incorrect claim: %+v", claim)
				}
				if j > 0 {
					prev := res.claims[j-1]
					if prev.CreatedAt.After(claim.CreatedAt) || (prev.CreatedAt.Equal(claim.CreatedAt) && prev.ID >= claim.ID) {
						t.Fatalf("batch is out of order: %s before %s", prev.ID, claim.ID)
					}
				}
				seen[claim.ID] = struct{}{}
			}
		}
	}
	if len(seen) != eventCount-1 {
		t.Fatalf("claimed %d events while oldest was locked, want %d", len(seen), eventCount-1)
	}
	if err := locked.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	last := claimBatch(t, repo, "relay-a", now, outbox.MaxClaimBatch)
	if len(last) != 1 || last[0].ID != oldest {
		t.Fatalf("claim after unlock = %+v, want only %s", last, oldest)
	}
	if more := claimBatch(t, repo, "relay-b", now, 1); len(more) != 0 {
		t.Fatalf("claimed events with active leases: %+v", more)
	}
}

func TestOutboxClaimExpiryAndOutcomes(t *testing.T) {
	pool := storetest.MigratedDB(t)
	seedPayment(t, pool)
	ctx := t.Context()
	repo := outbox.New(pool)
	now := time.Unix(1_800_000_000, 0).UTC()
	event := deniedEvent(now)
	if err := store.New(pool).WithTx(ctx, func(tx pgx.Tx) error {
		return repo.Insert(ctx, tx, event)
	}); err != nil {
		t.Fatal(err)
	}

	const worker = "relay"
	first := requireClaim(t, repo, worker, now, 1)
	expires := now.Add(30 * time.Second)
	if !first.ClaimedUntil.Equal(expires) {
		t.Fatalf("lease expires at %s, want %s", first.ClaimedUntil, expires)
	}
	if claims := claimBatch(t, repo, "other-relay", expires.Add(-time.Microsecond), 1); len(claims) != 0 {
		t.Fatalf("reclaimed before expiry: %+v", claims)
	}

	// Reuse the worker name to prove the attempt counter fences an old ack or failure.
	second := requireClaim(t, repo, worker, expires, 2)
	if err := repo.MarkPublished(ctx, first, expires); !errors.Is(err, outbox.ErrClaimLost) {
		t.Fatalf("stale ack error = %v, want ErrClaimLost", err)
	}
	if err := repo.RecordFailure(ctx, first, "stale failure"); !errors.Is(err, outbox.ErrClaimLost) {
		t.Fatalf("stale failure error = %v, want ErrClaimLost", err)
	}

	const failure = "broker unavailable"
	if err := repo.RecordFailure(ctx, second, failure); err != nil {
		t.Fatal(err)
	}
	var lastError string
	if err := pool.QueryRow(ctx, "SELECT last_error FROM outbox_events WHERE id = $1", event.ID).Scan(&lastError); err != nil {
		t.Fatal(err)
	}
	if lastError != failure {
		t.Fatalf("last_error = %q, want %q", lastError, failure)
	}
	third := requireClaim(t, repo, "other-relay", expires, 3)
	if err := repo.MarkPublished(ctx, third, expires); err != nil {
		t.Fatal(err)
	}

	var published time.Time
	var claimedBy, finalError *string
	var claimedUntil *time.Time
	if err := pool.QueryRow(ctx, `
SELECT published_at, claimed_by, claimed_until, last_error FROM outbox_events WHERE id = $1`, event.ID).
		Scan(&published, &claimedBy, &claimedUntil, &finalError); err != nil {
		t.Fatal(err)
	}
	if !published.Equal(expires) || claimedBy != nil || claimedUntil != nil || finalError != nil {
		t.Fatalf("published event metadata = %s, owner %v, expiry %v, error %v", published, claimedBy, claimedUntil, finalError)
	}
	if claims := claimBatch(t, repo, worker, expires.Add(time.Minute), 1); len(claims) != 0 {
		t.Fatalf("reclaimed a published event: %+v", claims)
	}
}

func deniedEvent(now time.Time) outbox.Event {
	return outbox.Event{
		ID: testEventID, Type: outbox.PaymentDenied, PaymentID: testPaymentID,
		Payload: []byte(`{"state": "DENIED"}`), CreatedAt: now,
	}
}

func seedPayment(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	if _, err := pool.Exec(ctx, "INSERT INTO agents (id, name) VALUES ($1, 'Outbox test')", testAgentID); err != nil {
		t.Fatal(err)
	}
	tag, err := pool.Exec(ctx, `
INSERT INTO payments (id, agent_id, service_id, idempotency_key, state, request, amount, network, asset, pay_to, payer)
SELECT $1, $2, id, 'outbox-test', 'CREATED', '{}', price, network, asset, pay_to,
       '0x0000000000000000000000000000000000000001'
FROM services WHERE gateway_path = '/paid/market-data'`, testPaymentID, testAgentID)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatal("missing demo service for payment fixture")
	}
}

func claimBatch(t *testing.T, repo *outbox.Repository, worker string, now time.Time, limit int) []outbox.Claim {
	t.Helper()
	claims, err := repo.ClaimBatch(t.Context(), worker, now, limit)
	if err != nil {
		t.Fatal(err)
	}
	return claims
}

func requireClaim(t *testing.T, repo *outbox.Repository, worker string, now time.Time, attempt int) outbox.Claim {
	t.Helper()
	claims := claimBatch(t, repo, worker, now, 1)
	if len(claims) != 1 || claims[0].ID != testEventID || claims[0].ClaimedBy != worker ||
		claims[0].PublishAttempts != attempt {
		t.Fatalf("claims = %+v, want event %s leased to %s on attempt %d", claims, testEventID, worker, attempt)
	}
	return claims[0]
}
