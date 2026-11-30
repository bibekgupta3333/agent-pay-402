package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	FailureStreamName   = "AGENTPAY_EVENT_FAILURES"
	failureConsumerName = "dead-letter-audit"
	maxDeliverySubject  = "$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES." + StreamName + "."
	maxDeliveryType     = "io.nats.jetstream.advisory.v1.max_deliver"
	failureStreamAge    = 7 * 24 * time.Hour
	failureStreamBytes  = 16 * 1024 * 1024
)

// EnsureFailureConsumer captures exhaustion advisories durably. Provision it
// before starting domain consumers, then pull its deliveries into HandleExhausted.
func EnsureFailureConsumer(ctx context.Context, js jetstream.StreamManager) (jetstream.Consumer, error) {
	want := jetstream.StreamConfig{
		Name: FailureStreamName, Subjects: []string{maxDeliverySubject + "*"},
		Storage: jetstream.FileStorage, Retention: jetstream.LimitsPolicy, Discard: jetstream.DiscardOld,
		MaxAge: failureStreamAge, MaxBytes: failureStreamBytes,
	}
	stream, err := js.Stream(ctx, want.Name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		stream, err = js.CreateStream(ctx, want)
		if errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			stream, err = js.Stream(ctx, want.Name)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("ensure event failure stream: %w", err)
	}
	got := stream.CachedInfo().Config
	if !slices.Equal(got.Subjects, want.Subjects) || got.Storage != want.Storage ||
		got.Retention != want.Retention || got.Discard != want.Discard ||
		got.MaxAge != want.MaxAge || got.MaxBytes != want.MaxBytes {
		return nil, fmt.Errorf("%w for %s", ErrStreamConfigMismatch, want.Name)
	}
	// This internal sink retries its Postgres write for as long as JetStream
	// retains the advisory. It never reruns the exhausted domain effect.
	consumer, err := stream.CreateConsumer(ctx, jetstream.ConsumerConfig{
		Durable: failureConsumerName, AckPolicy: jetstream.AckExplicitPolicy,
		AckWait: deliveryBackoff[0], MaxDeliver: -1, BackOff: slices.Clone(deliveryBackoff[:5]),
	})
	if err != nil {
		return nil, fmt.Errorf("ensure dead-letter advisory consumer: %w", err)
	}
	return consumer, nil
}

type sourceMessages interface {
	GetMsg(context.Context, uint64, ...jetstream.GetMsgOpt) (*jetstream.RawStreamMsg, error)
}

type deadLetterStore interface {
	DeadLetter(context.Context, Delivery, string) error
}

type advisoryMessage interface {
	Subject() string
	Data() []byte
	DoubleAck(context.Context) error
}

// HandleExhausted audits a broker exhaustion, including crashes or DB failures
// on the last attempt. The advisory stays unacked until Postgres commits.
func HandleExhausted(ctx context.Context, db deadLetterStore, source sourceMessages, msg advisoryMessage) error {
	var advisory struct {
		Type     string    `json:"type"`
		ID       string    `json:"id"`
		At       time.Time `json:"timestamp"`
		Stream   string    `json:"stream"`
		Consumer string    `json:"consumer"`
		Sequence uint64    `json:"stream_seq"`
		Attempts uint64    `json:"deliveries"`
	}
	if err := json.Unmarshal(msg.Data(), &advisory); err != nil {
		return fmt.Errorf("decode max-delivery advisory: %w", err)
	}
	if advisory.Type != maxDeliveryType || advisory.Stream != StreamName || advisory.ID == "" ||
		advisory.At.IsZero() || advisory.Sequence == 0 || advisory.Attempts == 0 ||
		msg.Subject() != maxDeliverySubject+advisory.Consumer {
		return errors.New("invalid max-delivery advisory")
	}
	if consumerFilter(advisory.Consumer) == "" {
		// The stream can also see advisories for operator-created consumers.
		return msg.DoubleAck(ctx)
	}
	delivery := Delivery{
		Consumer: advisory.Consumer, Sequence: advisory.Sequence, Attempts: advisory.Attempts, AdvisoryID: advisory.ID,
	}
	raw, err := source.GetMsg(ctx, advisory.Sequence)
	if err != nil && !errors.Is(err, jetstream.ErrMsgNotFound) && !errors.Is(err, jetstream.ErrStreamNotFound) {
		return fmt.Errorf("read exhausted source message: %w", err)
	}
	reason := "source_unavailable"
	if raw != nil && err == nil && !raw.Time.After(advisory.At) {
		// A newer message with the same stream sequence may belong to a recreated stream.
		delivery.Event = Event{ID: raw.Header.Get(nats.MsgIdHdr), Subject: raw.Subject, Payload: raw.Data}
		delivery.StoredAt = raw.Time
		reason = "max_deliveries"
	}
	if err := db.DeadLetter(ctx, delivery, reason); err != nil {
		return fmt.Errorf("persist exhausted delivery: %w", err)
	}
	return msg.DoubleAck(ctx)
}
