//go:build integration

package events_test

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
)

func TestEnsureStreamIdempotent(t *testing.T) {
	const streamName = "AGENTPAY_EVENTS"

	url := os.Getenv("NATS_URL")
	if url == "" {
		t.Skip("NATS_URL not set; start a test NATS server with JetStream and set NATS_URL")
	}
	conn, err := nats.Connect(url, nats.Timeout(5*time.Second))
	if err != nil {
		t.Fatalf("connect to NATS: %v", err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatalf("create JetStream client: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if _, err := js.Stream(ctx, streamName); !errors.Is(err, jetstream.ErrStreamNotFound) {
		t.Fatalf("test requires a JetStream account without %s, lookup error: %v", streamName, err)
	}
	if err := events.EnsureStream(ctx, js); err != nil {
		t.Fatalf("create event stream: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := js.DeleteStream(ctx, streamName); err != nil {
			t.Errorf("delete test stream: %v", err)
		}
	})

	created := streamInfo(t, ctx, js, streamName)
	cfg := created.Config
	if !slices.Equal(cfg.Subjects, []string{"agentpay.events.>"}) ||
		cfg.Retention != jetstream.LimitsPolicy || cfg.Discard != jetstream.DiscardOld ||
		cfg.Storage != jetstream.FileStorage || cfg.MaxAge != 7*24*time.Hour ||
		cfg.MaxBytes != 512*1024*1024 || cfg.Duplicates != 2*time.Minute {
		t.Fatalf("unexpected event stream configuration: %+v", cfg)
	}

	// A repeated startup must preserve both stored messages and operator settings.
	cfg.Description = "operator-owned description"
	if _, err := js.UpdateStream(ctx, cfg); err != nil {
		t.Fatalf("set test stream description: %v", err)
	}
	if _, err := js.Publish(ctx, "agentpay.events.payment.settled", []byte("test event")); err != nil {
		t.Fatalf("publish test event: %v", err)
	}
	before := streamInfo(t, ctx, js, streamName)
	if err := events.EnsureStream(ctx, js); err != nil {
		t.Fatalf("ensure existing stream: %v", err)
	}
	after := streamInfo(t, ctx, js, streamName)
	if !reflect.DeepEqual(before.Config, after.Config) || !before.Created.Equal(after.Created) ||
		before.State.Msgs != 1 || after.State.Msgs != before.State.Msgs ||
		after.State.LastSeq != before.State.LastSeq {
		t.Fatalf("repeated ensure changed the stream: before=%+v after=%+v", before, after)
	}

	cfg = after.Config
	cfg.MaxBytes /= 2
	if _, err := js.UpdateStream(ctx, cfg); err != nil {
		t.Fatalf("set incompatible byte limit: %v", err)
	}
	if err := events.EnsureStream(ctx, js); !errors.Is(err, events.ErrStreamConfigMismatch) {
		t.Fatalf("ensure with incompatible byte limit: got %v, want %v", err, events.ErrStreamConfigMismatch)
	}
	if got := streamInfo(t, ctx, js, streamName).Config.MaxBytes; got != cfg.MaxBytes {
		t.Fatalf("ensure changed the incompatible byte limit: got %d, want %d", got, cfg.MaxBytes)
	}
}

func streamInfo(t *testing.T, ctx context.Context, js jetstream.JetStream, name string) *jetstream.StreamInfo {
	t.Helper()
	stream, err := js.Stream(ctx, name)
	if err != nil {
		t.Fatalf("read stream %s: %v", name, err)
	}
	return stream.CachedInfo()
}
