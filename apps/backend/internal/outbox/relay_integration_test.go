//go:build integration

package outbox_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox/relayjetstream"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestRelayPublishesAndMarks(t *testing.T) {
	pool, repo, js, clk, event := newRelayFixture(t)
	actual := relayjetstream.New(js)
	pub := publishFunc(func(ctx context.Context, subject string, payload []byte, messageID string) error {
		// A separate transaction must see the committed lease and acquire the row lock.
		// Finish it before calling the actual publisher.
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var owner string
			var marked bool
			if err := tx.QueryRow(ctx, `
SELECT claimed_by, published_at IS NOT NULL
FROM outbox_events WHERE id = $1 FOR UPDATE NOWAIT`, event.ID).Scan(&owner, &marked); err != nil {
				return err
			}
			if owner != "relay-a" || marked {
				t.Fatalf("at publish, owner = %q, marked = %v, want relay-a and false", owner, marked)
			}
			return nil
		})
		if err != nil {
			return err
		}
		return actual.Publish(ctx, subject, payload, messageID)
	})

	n, err := outbox.NewRelay(repo, pub, clk, "relay-a").RunOnce(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v, want one mark", n, err)
	}
	assertRelayRow(t, pool, event.ID, clk.Now(), 1)
	streamMessage(t, js, event)
}

func TestRelayCrashAfterPublishNoDuplicateDelivery(t *testing.T) {
	pool, repo, js, clk, event := newRelayFixture(t)
	pub := relayjetstream.New(js)
	crashed := errors.New("interrupted after PubAck before writing mark")
	interrupted := interruptedMark{RelayRepository: repo, err: crashed}
	n, err := outbox.NewRelay(interrupted, pub, clk, "first-relay").RunOnce(t.Context())
	if n != 0 || !errors.Is(err, crashed) {
		t.Fatalf("first RunOnce = %d, %v, want interrupted mark", n, err)
	}
	assertRelayRow(t, pool, event.ID, time.Time{}, 1)
	streamMessage(t, js, event)

	restarted := outbox.NewRelay(repo, pub, clk, "second-relay")
	if n, err := restarted.RunOnce(t.Context()); n != 0 || err != nil {
		t.Fatalf("RunOnce during the previous lease = %d, %v, want no claim", n, err)
	}
	clk.Advance(outbox.ClaimLease)
	if n, err := restarted.RunOnce(t.Context()); n != 1 || err != nil {
		t.Fatalf("RunOnce after lease expiry = %d, %v, want one mark from duplicate PubAck", n, err)
	}
	assertRelayRow(t, pool, event.ID, clk.Now(), 2)
	streamMessage(t, js, event)
}

type interruptedMark struct {
	outbox.RelayRepository
	err error
}

func (r interruptedMark) MarkPublished(context.Context, outbox.Claim, time.Time) error {
	return r.err
}

func newRelayFixture(t *testing.T) (*pgxpool.Pool, *outbox.Repository, jetstream.JetStream, *clock.Fake, outbox.Event) {
	t.Helper()
	// The events package also creates the canonical stream in its own tests.
	// Use a dedicated JetStream account/server so the suites can run independently.
	url := os.Getenv("OUTBOX_TEST_NATS_URL")
	if url == "" {
		t.Skip("set OUTBOX_TEST_NATS_URL to a dedicated test JetStream server")
	}
	pool := storetest.MigratedDB(t)
	conn, err := nats.Connect(url, nats.Timeout(5*time.Second))
	if err != nil {
		t.Fatalf("connect to test NATS: %v", err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := js.Stream(ctx, events.StreamName); !errors.Is(err, jetstream.ErrStreamNotFound) {
		t.Fatalf("test needs a JetStream account without %s, lookup error: %v", events.StreamName, err)
	}
	if err := events.EnsureStream(ctx, js); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := js.DeleteStream(ctx, events.StreamName); err != nil {
			t.Errorf("delete test stream: %v", err)
		}
	})
	seedPayment(t, pool)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	event := deniedEvent(clk.Now())
	repo := outbox.New(pool)
	if err := store.New(pool).WithTx(ctx, func(tx pgx.Tx) error {
		return repo.Insert(ctx, tx, event)
	}); err != nil {
		t.Fatal(err)
	}
	return pool, repo, js, clk, event
}

func assertRelayRow(t *testing.T, pool *pgxpool.Pool, id string, wantPublished time.Time, wantAttempts int) {
	t.Helper()
	var published *time.Time
	var attempts int
	var owner, failure *string
	if err := pool.QueryRow(t.Context(), `
SELECT published_at, publish_attempts, claimed_by, last_error FROM outbox_events WHERE id = $1`, id).
		Scan(&published, &attempts, &owner, &failure); err != nil {
		t.Fatal(err)
	}
	if wantPublished.IsZero() {
		if published != nil || owner == nil {
			t.Fatalf("interrupted mark: published = %v, owner = %v, want an unpublished leased row", published, owner)
		}
	} else if published == nil || !published.Equal(wantPublished) || owner != nil {
		t.Fatalf("marked row: published = %v, owner = %v, want %v and no lease", published, owner, wantPublished)
	}
	if attempts != wantAttempts || failure != nil {
		t.Fatalf("attempts = %d, last error = %v, want %d attempts and no publish failure", attempts, failure, wantAttempts)
	}
}

func streamMessage(t *testing.T, js jetstream.JetStream, event outbox.Event) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := js.Stream(ctx, events.StreamName)
	if err != nil {
		t.Fatal(err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.State.Msgs != 1 || info.State.FirstSeq != info.State.LastSeq {
		t.Fatalf("stream state = %+v, want exactly one stored delivery", info.State)
	}
	msg, err := stream.GetMsg(ctx, info.State.FirstSeq)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Subject != "agentpay.events.payment.denied" || msg.Header.Get("Nats-Msg-Id") != event.ID ||
		string(msg.Data) != string(event.Payload) {
		t.Fatalf("stored message: subject = %q, ID = %q, payload = %q", msg.Subject, msg.Header.Get("Nats-Msg-Id"), msg.Data)
	}
}
