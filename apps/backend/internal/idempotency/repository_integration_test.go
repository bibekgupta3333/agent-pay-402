//go:build integration

package idempotency

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestIdempotencyClaimAndReplay(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	fake := clock.NewFake(time.Unix(1_800_000_000, 0).UTC())
	repo := New(db, fake)
	agent := insertTestAgent(t, pool, "first")
	otherAgent := insertTestAgent(t, pool, "second")
	const key = "purchase-1"
	hash := HashRequest("POST", "/v1/purchases", []byte(`{"quantity":1}`))
	changed := HashRequest("POST", "/v1/purchases", []byte(`{"quantity":2}`))

	first, err := repo.Begin(ctx, agent, key, hash)
	if err != nil || first.LeaseToken == "" || first.PaymentID != "" || first.Replay != nil {
		t.Fatalf("first claim = %+v, %v", first, err)
	}
	other, err := repo.Begin(ctx, otherAgent, key, changed)
	if err != nil || other.LeaseToken == "" || other.LeaseToken == first.LeaseToken {
		t.Fatalf("second agent's claim = %+v, %v", other, err)
	}
	paymentID := insertTestPayment(t, pool, agent, key, payment.StateCreated)
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		return repo.AttachPayment(ctx, tx, agent, key, first.LeaseToken, paymentID)
	}); err != nil {
		t.Fatalf("attach payment: %v", err)
	}

	if _, err := repo.Begin(ctx, agent, key, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed request = %v, want conflict", err)
	}
	fake.Advance(59*time.Second + time.Millisecond)
	busy, err := repo.Begin(ctx, agent, key, hash)
	if !errors.Is(err, ErrInProgress) || busy.RetryAfter != time.Second || busy.LeaseToken != "" {
		t.Fatalf("active lease = %+v, %v, want in-progress with one second retry", busy, err)
	}
	fake.Advance(999 * time.Millisecond)
	resumed, err := repo.Begin(ctx, agent, key, hash)
	if err != nil || resumed.LeaseToken == "" || resumed.LeaseToken == first.LeaseToken || resumed.PaymentID != paymentID {
		t.Fatalf("resumed claim = %+v, %v, want new token for the same payment", resumed, err)
	}

	want := Response{StatusCode: 422, Body: json.RawMessage("{ \"z\": 2,\n  \"a\": 1 }")}
	err = db.WithTx(ctx, func(tx pgx.Tx) error {
		return repo.Complete(ctx, tx, agent, key, resumed.LeaseToken, want)
	})
	if !errors.Is(err, ErrClaimNotWritable) {
		t.Fatalf("complete with nonterminal payment = %v, want ErrClaimNotWritable", err)
	}
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		_, err := store.Transition(ctx, tx, paymentID, payment.StateCreated, 1, payment.EventPolicyDeny)
		if err != nil {
			return err
		}
		if err := repo.Complete(ctx, tx, agent, key, first.LeaseToken, want); !errors.Is(err, ErrClaimNotWritable) {
			t.Errorf("superseded token = %v, want ErrClaimNotWritable", err)
		}
		return repo.Complete(ctx, tx, agent, key, resumed.LeaseToken, want)
	}); err != nil {
		t.Fatalf("complete terminal payment: %v", err)
	}

	replay, err := repo.Begin(ctx, agent, key, hash)
	if err != nil || replay.LeaseToken != "" || replay.PaymentID != paymentID || replay.Replay == nil ||
		replay.Replay.StatusCode != want.StatusCode || !bytes.Equal(replay.Replay.Body, want.Body) {
		t.Fatalf("replay = %+v (response %+v), %v, want original status, bytes, and payment", replay, replay.Replay, err)
	}
	if _, err := repo.Begin(ctx, agent, key, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed request after completion = %v, want conflict", err)
	}
}

func TestIdempotencyExpiry(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	start := time.Unix(1_800_000_000, 0).UTC()
	fake := clock.NewFake(start)
	repo := New(db, fake)
	agent := insertTestAgent(t, pool, "expiry")
	hash := HashRequest("POST", "/expiry", nil)

	claim := func(key string) Claim {
		t.Helper()
		got, err := repo.Begin(ctx, agent, key, hash)
		if err != nil || got.LeaseToken == "" {
			t.Fatalf("claim %q = %+v, %v", key, got, err)
		}
		return got
	}
	complete := func(key string) {
		t.Helper()
		token := claim(key).LeaseToken
		if err := db.WithTx(ctx, func(tx pgx.Tx) error {
			return repo.Complete(ctx, tx, agent, key, token, Response{StatusCode: 200, Body: json.RawMessage(`{}`)})
		}); err != nil {
			t.Fatalf("complete %q: %v", key, err)
		}
	}
	purge := func(want int64) {
		t.Helper()
		if got, err := repo.PurgeExpired(ctx); err != nil || got != want {
			t.Fatalf("purge at %s = %d, %v, want %d", fake.Now(), got, err, want)
		}
	}

	complete("old")
	claim("pending")
	const unknownKey = "unknown"
	inFlight := claim(unknownKey)
	unknownID := insertTestPayment(t, pool, agent, unknownKey, payment.StateUnknown)
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		return repo.AttachPayment(ctx, tx, agent, unknownKey, inFlight.LeaseToken, unknownID)
	}); err != nil {
		t.Fatalf("attach unknown payment: %v", err)
	}

	fake.Advance(time.Hour)
	complete("fresh")
	fake.Set(start.Add(7*24*time.Hour - time.Second))
	purge(0)
	fake.Advance(time.Second)
	purge(1)
	purge(0)

	claim("old")
	if got, err := repo.Begin(ctx, agent, "fresh", hash); err != nil || got.Replay == nil {
		t.Fatalf("fresh key after purge = %+v, %v, want replay", got, err)
	}
	resumed := claim(unknownKey)
	if resumed.PaymentID != unknownID || resumed.LeaseToken == inFlight.LeaseToken {
		t.Fatalf("unknown lease after purge = %+v, want same payment and new lease", resumed)
	}
	// An expired, unlinked in-progress claim is also retained.
	var created time.Time
	if err := pool.QueryRow(ctx, "SELECT created_at FROM idempotency_keys WHERE agent_id = $1 AND key = 'pending'", agent).
		Scan(&created); err != nil || !created.Equal(start) {
		t.Fatalf("pending key after purge = %s, %v, want original claim", created, err)
	}
}

func insertTestAgent(t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(t.Context(), "INSERT INTO agents (name) VALUES ($1) RETURNING id::text", name).
		Scan(&id); err != nil {
		t.Fatalf("insert test agent: %v", err)
	}
	return id
}

func insertTestPayment(t *testing.T, pool *pgxpool.Pool, agent, key string, state payment.State) string {
	t.Helper()
	const query = `
		INSERT INTO payments (agent_id, service_id, idempotency_key, state, request, amount,
		                      network, asset, pay_to, payer, nonce, valid_before, signed_payload)
		SELECT $1, id, $2, $3, '{}', price, network, asset, pay_to,
		       '0x0000000000000000000000000000000000000001',
		       digest($2, 'sha256'), '2030-01-01T00:00:00Z', '{}'
		FROM services WHERE gateway_path = '/paid/market-data'
		RETURNING payments.id::text`
	var id string
	if err := pool.QueryRow(t.Context(), query, agent, key, state).Scan(&id); err != nil {
		t.Fatalf("insert test payment: %v", err)
	}
	return id
}
