//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"reflect"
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

const (
	replayAgentID   = "0193a0b0-0000-7000-8000-000000000701"
	replayPaymentID = "0193a0b0-0000-7000-8000-000000000702"
	replayOldID     = "0193a0b0-0000-7000-8000-000000000703"
	replayEventID   = "0193a0b0-0000-7000-8000-000000000704"
	replayPendingID = "0193a0b0-0000-7000-8000-000000000705"
)

func TestRepublishSinceIsDedupedByConsumers(t *testing.T) {
	natsURL := os.Getenv("REPUBLISH_TEST_NATS_URL")
	if natsURL == "" {
		t.Skip("set REPUBLISH_TEST_NATS_URL to a dedicated test JetStream account")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	conn, err := nats.Connect(natsURL, nats.Timeout(3*time.Second))
	if err != nil {
		t.Fatal("connect to dedicated test NATS")
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Stream(ctx, events.StreamName); !errors.Is(err, jetstream.ErrStreamNotFound) {
		t.Fatalf("dedicated JetStream account must start without %s: %v", events.StreamName, err)
	}
	if err := events.EnsureStream(ctx, js); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := js.DeleteStream(ctx, events.StreamName); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
			t.Error(err)
		}
	})

	pool := replayTestDB(t)
	repo := outbox.New(pool)
	since := time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	old := insertReplayEvent(t, pool, repo, replayOldID, since.Add(-time.Microsecond))
	current := insertReplayEvent(t, pool, repo, replayEventID, since)
	relay := outbox.NewRelay(repo, relayjetstream.New(js), clock.System{}, "replay-test-relay")
	if count, err := relay.RunOnce(ctx); err != nil || count != 2 {
		t.Fatalf("initial relay acknowledged %d events: %v", count, err)
	}
	insertReplayEvent(t, pool, repo, replayPendingID, since)
	db := events.NewAuditRepository(store.New(pool))
	consumers := []struct {
		name   string
		effect events.Effect
	}{
		{events.ReconcileConsumer, events.ScheduleReconciliation},
		{events.StatsConsumer, events.RefreshPaymentStats},
		{events.AuditConsumer, db.RecordEvent},
	}
	effects := make(map[string]map[string]int)
	handle := func(spec int, want outbox.Event) {
		t.Helper()
		name := consumers[spec].name
		c, err := events.EnsureConsumer(ctx, js, name)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := c.Next(jetstream.FetchMaxWait(2 * time.Second))
		if err != nil {
			t.Fatal(err)
		}
		id := msg.Headers().Get(nats.MsgIdHdr)
		if id != want.ID || msg.Subject() != "agentpay.events.payment.unknown" || string(msg.Data()) != string(want.Payload) {
			t.Fatalf("%s delivery got ID %q subject %q payload %q, want event %s: %s", name, id, msg.Subject(), msg.Data(), want.ID, want.Payload)
		}
		if effects[name] == nil {
			effects[name] = make(map[string]int)
		}
		if err := events.HandleDelivery(ctx, db, msg, func(ctx context.Context, tx pgx.Tx, event events.Event) error {
			effects[name][event.ID]++
			return consumers[spec].effect(ctx, tx, event)
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range consumers {
		handle(i, old)
		handle(i, current)
	}
	before := replayOutboxState(t, pool)
	if err := js.DeleteStream(ctx, events.StreamName); err != nil {
		t.Fatal(err)
	}

	databaseURL, err := url.Parse(os.Getenv("DATABASE_URL"))
	if err != nil || databaseURL == nil || (databaseURL.Scheme != "postgres" && databaseURL.Scheme != "postgresql") {
		t.Fatal("the replay CLI fixture requires DATABASE_URL in PostgreSQL URL form")
	}
	testDatabase := pool.Config().ConnConfig.Database
	databaseURL.Path = "/" + testDatabase
	databaseURL.RawPath = ""
	query := databaseURL.Query()
	for _, parameter := range []string{"dbname", "database"} {
		if query.Has(parameter) {
			query.Set(parameter, testDatabase)
		}
	}
	databaseURL.RawQuery = query.Encode()
	t.Setenv("DATABASE_URL", databaseURL.String())
	t.Setenv("NATS_URL", natsURL)
	previousArgs := os.Args
	t.Cleanup(func() { os.Args = previousArgs })
	os.Args = []string{"agentpayd", "relay", "--republish-since", since.Format(time.RFC3339)}

	if code := run(); code != 0 {
		t.Fatalf("relay CLI exit = %d, want 0", code)
	}
	rebuilt, err := js.Stream(ctx, events.StreamName)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := rebuilt.Info(ctx); err != nil || info.State.Msgs != 1 {
		t.Fatalf("replayed stream info = %+v, %v, want only the cutoff event", info, err)
	}
	for i := range consumers {
		handle(i, current)
		name := consumers[i].name
		if got := effects[name]; len(got) != 2 || got[old.ID] != 1 || got[current.ID] != 1 {
			t.Fatalf("%s effects = %+v, want each effect once", name, got)
		}
		var processed int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM processed_events WHERE consumer = $1", name).Scan(&processed); err != nil || processed != 2 {
			t.Fatalf("%s processed count = %d, err = %v, want 2", name, processed, err)
		}
	}
	if after := replayOutboxState(t, pool); !reflect.DeepEqual(before, after) {
		t.Fatalf("outbox state changed during replay: before=%v after=%v", before, after)
	}
}

func replayTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := storetest.MigratedDB(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, "INSERT INTO agents (id, name) VALUES ($1, 'Replay fixture')", replayAgentID); err != nil {
		t.Fatal(err)
	}
	tag, err := pool.Exec(ctx, `
INSERT INTO payments (id, agent_id, service_id, idempotency_key, state, request,
                      amount, network, asset, pay_to, payer, nonce, valid_before,
                      signed_payload, recon_next_check_at)
SELECT $1, $2, id, 'replay-fixture', 'UNKNOWN', '{}', price, network, asset, pay_to,
       '0x0000000000000000000000000000000000000001', decode(repeat('aa', 32), 'hex'),
       now() + interval '1 hour', '{}', now() + interval '1 hour'
FROM services WHERE gateway_path = '/paid/market-data'`, replayPaymentID, replayAgentID)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("seed payment: rows=%d err=%v", tag.RowsAffected(), err)
	}
	return pool
}

func insertReplayEvent(t *testing.T, pool *pgxpool.Pool, repo *outbox.Repository, id string, at time.Time) outbox.Event {
	t.Helper()
	ctx := t.Context()
	payload, err := json.Marshal(map[string]string{"payment_id": replayPaymentID, "event_id": id})
	if err != nil {
		t.Fatal(err)
	}
	event := outbox.Event{ID: id, Type: outbox.PaymentUnknown, PaymentID: replayPaymentID, Payload: payload, CreatedAt: at}
	if err := store.New(pool).WithTx(ctx, func(tx pgx.Tx) error { return repo.Insert(ctx, tx, event) }); err != nil {
		t.Fatal(err)
	}
	// Observe the exact serialized JSONB payload the relay will read.
	if err := pool.QueryRow(ctx, "SELECT payload FROM outbox_events WHERE id = $1", id).Scan(&event.Payload); err != nil {
		t.Fatal(err)
	}
	return event
}

func replayOutboxState(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), "SELECT to_jsonb(e)::text FROM outbox_events e ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}
