//go:build integration

package events_test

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

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const (
	consumerEventID = "0193a0b0-0000-7000-8000-000000000601"
	auditSubject    = "agentpay.events.payment.settled"
	auditPayload    = `{"state":"SETTLED"}`
)

func TestConsumerRedeliveryIsIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, js := consumerJetStream(t)
	ensureConsumerTestStream(t, ctx, js, events.StreamName, events.EnsureStream)
	pool := storetest.MigratedDB(t)
	repo := events.NewAuditRepository(store.New(pool))
	firstConn, firstJS := consumerJetStream(t)
	consumer, err := events.EnsureConsumer(ctx, firstJS, events.AuditConsumer)
	if err != nil {
		t.Fatal(err)
	}
	cfg := consumer.CachedInfo().Config
	if cfg.AckPolicy != jetstream.AckExplicitPolicy || cfg.MaxDeliver != 8 || cfg.AckWait != 30*time.Second ||
		len(cfg.BackOff) != 8 || cfg.FilterSubject != "agentpay.events.>" {
		t.Fatalf("unexpected consumer configuration: %+v", cfg)
	}
	publishAuditFixture(t, ctx, js)
	first := consumerNext(t, consumer)
	calls := 0
	effect := func(ctx context.Context, tx pgx.Tx, event events.Event) error {
		calls++
		return repo.RecordEvent(ctx, tx, event)
	}
	// Commit the effect, then request another delivery in place of an ACK.
	event := events.Event{ID: first.Headers().Get(nats.MsgIdHdr), Subject: first.Subject(), Payload: first.Data()}
	if err := repo.Process(ctx, events.AuditConsumer, event, effect); err != nil {
		t.Fatal(err)
	}
	if err := first.NakWithDelay(30 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := firstConn.Flush(); err != nil {
		t.Fatal(err)
	}
	firstConn.Close()

	_, restartedJS := consumerJetStream(t)
	restarted, err := events.EnsureConsumer(ctx, restartedJS, events.AuditConsumer)
	if err != nil {
		t.Fatal(err)
	}
	second := consumerNext(t, restarted)
	meta, err := second.Metadata()
	if err != nil || meta.NumDelivered != 2 {
		t.Fatalf("redelivery metadata = %+v, %v", meta, err)
	}
	if err := events.HandleDelivery(ctx, repo, second, effect); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("effect ran %d times, want once", calls)
	}
	assertAuditCounts(t, pool, 1, 1, 0)
}

func TestAuditRepositoryRollsBackEffectAndIgnoresLateDeadLetter(t *testing.T) {
	pool := storetest.MigratedDB(t)
	ctx := t.Context()
	repo := events.NewAuditRepository(store.New(pool))
	event := events.Event{ID: consumerEventID, Subject: auditSubject, Payload: []byte(auditPayload)}
	fail := errors.New("fail after recording audit event")
	err := repo.Process(ctx, events.AuditConsumer, event, func(ctx context.Context, tx pgx.Tx, e events.Event) error {
		if err := repo.RecordEvent(ctx, tx, e); err != nil {
			return err
		}
		return fail
	})
	if !errors.Is(err, fail) {
		t.Fatalf("Process error = %v, want %v", err, fail)
	}
	assertAuditCounts(t, pool, 0, 0, 0)
	if err := repo.Process(ctx, events.AuditConsumer, event, repo.RecordEvent); err != nil {
		t.Fatal(err)
	}
	d := events.Delivery{Event: event, Consumer: events.AuditConsumer, Sequence: 1, Attempts: 8}
	if err := repo.DeadLetter(ctx, d, "max_deliveries"); err != nil {
		t.Fatal(err)
	}
	assertAuditCounts(t, pool, 1, 1, 0)
}

func TestExhaustedDeliveryIsDurablyAudited(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, js := consumerJetStream(t)
	ensureConsumerTestStream(t, ctx, js, events.StreamName, events.EnsureStream)
	ensureConsumerTestStream(t, ctx, js, events.FailureStreamName, func(ctx context.Context, mgr jetstream.StreamManager) error {
		_, err := events.EnsureFailureConsumer(ctx, mgr)
		return err
	})
	failures, err := events.EnsureFailureConsumer(ctx, js)
	if err != nil {
		t.Fatal(err)
	}
	// Keep eight actual broker deliveries, with a short clock for this test.
	consumer, err := js.CreateConsumer(ctx, events.StreamName, jetstream.ConsumerConfig{
		Durable: events.AuditConsumer, FilterSubject: "agentpay.events.>", AckPolicy: jetstream.AckExplicitPolicy,
		AckWait: 60 * time.Millisecond, MaxDeliver: events.MaxDeliveries,
	})
	if err != nil {
		t.Fatal(err)
	}
	publishAuditFixture(t, ctx, js)
	for attempt := uint64(1); attempt <= events.MaxDeliveries; attempt++ {
		meta, err := consumerNext(t, consumer).Metadata()
		if err != nil || meta.NumDelivered != attempt {
			t.Fatalf("delivery %d, metadata = %+v, err = %v", attempt, meta, err)
		}
		// Simulate a dead worker, including at its last attempt. Leave it unacked.
	}
	// Resume pulling as a restarted worker would. Some brokers discover
	// exhaustion when checking the next eligible delivery.
	batch, err := consumer.Fetch(1, jetstream.FetchMaxWait(300*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	for msg := range batch.Messages() {
		t.Fatalf("unexpected delivery beyond cap: %s", msg.Subject())
	}
	if err := batch.Error(); err != nil && !errors.Is(err, nats.ErrTimeout) {
		t.Fatal(err)
	}
	advisory := consumerNext(t, failures)
	source, err := js.Stream(ctx, events.StreamName)
	if err != nil {
		t.Fatal(err)
	}
	pool := storetest.MigratedDB(t)
	repo := events.NewAuditRepository(store.New(pool))
	if err := events.HandleExhausted(ctx, repo, source, advisory); err != nil {
		t.Fatal(err)
	}
	assertAuditCounts(t, pool, 0, 0, 1)
	var id, subject, payload, reason, attempts string
	if err := pool.QueryRow(ctx, `
SELECT event_id::text, subject, convert_from(payload, 'UTF8'), reason, deliveries::text
FROM event_dead_letters WHERE consumer = $1`, events.AuditConsumer).Scan(&id, &subject, &payload, &reason, &attempts); err != nil {
		t.Fatal(err)
	}
	if id != consumerEventID || subject != auditSubject || payload != auditPayload || reason != "max_deliveries" || attempts != "8" {
		t.Fatalf("unexpected dead letter: %q %q %q %q %q", id, subject, payload, reason, attempts)
	}
	event := events.Event{ID: id, Subject: subject, Payload: []byte(payload)}
	if err := repo.DeadLetter(ctx, events.Delivery{
		Event: event, Consumer: events.AuditConsumer, Sequence: 1, Attempts: 8,
	}, "effect_failed"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Process(ctx, events.AuditConsumer, event, repo.RecordEvent); err != nil {
		t.Fatal(err)
	}
	assertAuditCounts(t, pool, 0, 0, 1)
}

func consumerJetStream(t *testing.T) (*nats.Conn, jetstream.JetStream) {
	t.Helper()
	url := os.Getenv("NATS_URL")
	if url == "" {
		t.Skip("set NATS_URL to a dedicated test JetStream instance")
	}
	conn, err := nats.Connect(url, nats.Timeout(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	return conn, js
}

func ensureConsumerTestStream(t *testing.T, ctx context.Context, js jetstream.JetStream, name string, ensure func(context.Context, jetstream.StreamManager) error) {
	t.Helper()
	if _, err := js.Stream(ctx, name); !errors.Is(err, jetstream.ErrStreamNotFound) {
		t.Fatalf("test needs a dedicated JetStream account without %s, lookup: %v", name, err)
	}
	if err := ensure(ctx, js); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := js.DeleteStream(ctx, name); err != nil {
			t.Errorf("delete test stream: %v", err)
		}
	})
}

func publishAuditFixture(t *testing.T, ctx context.Context, js jetstream.JetStream) {
	t.Helper()
	if _, err := js.Publish(ctx, auditSubject, []byte(auditPayload), jetstream.WithMsgID(consumerEventID)); err != nil {
		t.Fatal(err)
	}
}

func consumerNext(t *testing.T, consumer jetstream.Consumer) jetstream.Msg {
	t.Helper()
	msg, err := consumer.Next(jetstream.FetchMaxWait(3 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func assertAuditCounts(t *testing.T, pool *pgxpool.Pool, processed, recorded, deadLetters int) {
	t.Helper()
	var p, r, d int
	if err := pool.QueryRow(t.Context(), `SELECT
(SELECT count(*) FROM processed_events), (SELECT count(*) FROM audit_sink_events), (SELECT count(*) FROM event_dead_letters)`).
		Scan(&p, &r, &d); err != nil {
		t.Fatal(err)
	}
	if p != processed || r != recorded || d != deadLetters {
		t.Fatalf("processed/audit/DLQ counts = %d/%d/%d, want %d/%d/%d", p, r, d, processed, recorded, deadLetters)
	}
}
