//go:build integration

package outbox_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestRepublishSincePagesWithoutTouchingLiveState(t *testing.T) {
	pool := storetest.MigratedDB(t)
	seedPayment(t, pool)
	ctx := t.Context()
	since := time.Unix(1_700_000_000, 0)
	const selected = 101
	if _, err := pool.Exec(ctx, `
INSERT INTO outbox_events (id, type, payment_id, payload, created_at, published_at)
SELECT gen_random_uuid(), 'payment.denied', $1, '{"selected":true}', $2, $3
FROM generate_series(1, $4::integer)`, testPaymentID, since.Add(time.Microsecond), since.Add(time.Second), selected); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO outbox_events (id, type, payment_id, payload, created_at, published_at)
VALUES
    (gen_random_uuid(), 'payment.denied', $1, '{}', $2, $3),
    (gen_random_uuid(), 'payment.denied', $1, '{}', $3, NULL),
    (gen_random_uuid(), 'payment.denied', $1, '{}', $3, 'infinity')`, testPaymentID, since, since.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	repo := outbox.New(pool)
	seen := make(map[string]bool)
	collect := publishFunc(func(_ context.Context, subject string, payload []byte, id string) error {
		if id == "" || seen[id] || subject != "agentpay.events.payment.denied" || string(payload) != `{"selected": true}` {
			t.Fatalf("unexpected replay: id=%s, subject=%s, payload=%s", id, subject, payload)
		}
		seen[id] = true
		return nil
	})
	// The nanosecond cutoff excludes the row at exactly since.
	count, err := repo.RepublishSince(ctx, collect, since.Add(time.Nanosecond))
	if err != nil || count != selected || len(seen) != selected {
		t.Fatalf("replay acknowledged %d (%d distinct), err=%v, want %d", count, len(seen), err, selected)
	}

	unavailable := errors.New("publish unavailable")
	attempts := 0
	failure := publishFunc(func(context.Context, string, []byte, string) error {
		attempts++
		if attempts == 3 {
			return unavailable
		}
		return nil
	})
	if count, err := repo.RepublishSince(ctx, failure, since); count != 2 || !errors.Is(err, unavailable) {
		t.Fatalf("partial replay acknowledged %d, err=%v, want two and publish error", count, err)
	}
	var pending, attemptsChanged int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE published_at IS NULL), count(*) FILTER (WHERE publish_attempts <> 0)
FROM outbox_events`).Scan(&pending, &attemptsChanged); err != nil || pending != 1 || attemptsChanged != 0 {
		t.Fatalf("live outbox changed: pending=%d attempts-changed=%d err=%v", pending, attemptsChanged, err)
	}
}
