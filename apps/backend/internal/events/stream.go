package events

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// StreamName is the JetStream stream that holds AgentPay domain events.
const StreamName = "AGENTPAY_EVENTS"

// ErrStreamConfigMismatch indicates an existing stream with incompatible settings.
var ErrStreamConfigMismatch = errors.New("incompatible event stream configuration")

// EnsureStream provisions the event stream and verifies the settings required by D-43.
// Existing streams are left intact because changing retention can discard events.
func EnsureStream(ctx context.Context, js jetstream.StreamManager) error {
	want := jetstream.StreamConfig{
		Name:       StreamName,
		Subjects:   []string{"agentpay.events.>"},
		Retention:  jetstream.LimitsPolicy,
		Discard:    jetstream.DiscardOld,
		Storage:    jetstream.FileStorage,
		MaxAge:     7 * 24 * time.Hour,
		MaxBytes:   512 * 1024 * 1024,
		Duplicates: 2 * time.Minute,
	}

	stream, err := js.Stream(ctx, want.Name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		stream, err = js.CreateStream(ctx, want)
		if errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			// Another worker may have created the stream after our lookup.
			stream, err = js.Stream(ctx, want.Name)
		}
	}
	if err != nil {
		return fmt.Errorf("ensure stream %s: %w", want.Name, err)
	}

	got := stream.CachedInfo().Config
	if !slices.Equal(got.Subjects, want.Subjects) ||
		got.Retention != want.Retention || got.Discard != want.Discard ||
		got.Storage != want.Storage || got.MaxAge != want.MaxAge ||
		got.MaxBytes != want.MaxBytes || got.Duplicates != want.Duplicates {
		return fmt.Errorf("%w for %s (subjects=%v, retention=%v, discard=%v, storage=%v, max age=%s, max bytes=%d, duplicate window=%s)",
			ErrStreamConfigMismatch, want.Name, got.Subjects, got.Retention, got.Discard, got.Storage,
			got.MaxAge, got.MaxBytes, got.Duplicates)
	}
	return nil
}
