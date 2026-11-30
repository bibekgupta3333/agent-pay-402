package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/failpoint"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
)

const (
	ReconcileConsumer = "reconcile-trigger"
	StatsConsumer     = "stats"
	AuditConsumer     = "audit-sink"
	MaxDeliveries     = 8
)

// The first delay is the 30 s AckWait. The final timeout limits how long
// recovery via an exhaustion advisory waits after an interrupted last delivery.
var deliveryBackoff = [MaxDeliveries]time.Duration{
	30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute,
	8 * time.Minute, 8 * time.Minute, 8 * time.Minute, 30 * time.Second,
}

func consumerFilter(name string) string {
	switch name {
	case ReconcileConsumer:
		return "agentpay.events.payment.unknown"
	case StatsConsumer, AuditConsumer:
		return "agentpay.events.>"
	default:
		return ""
	}
}

// EnsureConsumer creates or binds a known durable pull consumer on AGENTPAY_EVENTS.
// Broker progress is preserved by the create-only operation, which rejects config drift.
func EnsureConsumer(ctx context.Context, js jetstream.StreamConsumerManager, name string) (jetstream.Consumer, error) {
	filter := consumerFilter(name)
	if filter == "" {
		return nil, fmt.Errorf("unknown event consumer %q", name)
	}
	consumer, err := js.CreateConsumer(ctx, StreamName, jetstream.ConsumerConfig{
		Durable: name, FilterSubject: filter, AckPolicy: jetstream.AckExplicitPolicy,
		AckWait: deliveryBackoff[0], MaxDeliver: MaxDeliveries, BackOff: slices.Clone(deliveryBackoff[:]),
	})
	if err != nil {
		return nil, fmt.Errorf("ensure event consumer %s: %w", name, err)
	}
	return consumer, nil
}

// Event is the ID and immutable payload published by the outbox relay.
type Event struct {
	ID      string
	Subject string
	Payload []byte
}

// Effect runs in the same Postgres transaction as the processed-event insert.
// It must restrict side effects to that transaction.
type Effect func(context.Context, pgx.Tx, Event) error

// Delivery contains the source metadata needed to persist a dead letter.
type Delivery struct {
	Event
	Consumer   string
	Sequence   uint64
	Attempts   uint64
	StoredAt   time.Time
	AdvisoryID string
}

// ConsumerStore commits idempotent effects and persists terminal failures.
type ConsumerStore interface {
	Process(ctx context.Context, consumer string, event Event, effect Effect) error
	DeadLetter(ctx context.Context, delivery Delivery, reason string) error
}

type consumerMessage interface {
	Metadata() (*jetstream.MsgMetadata, error)
	Subject() string
	Headers() nats.Header
	Data() []byte
	DoubleAck(context.Context) error
	NakWithDelay(time.Duration) error
	Term() error
}

// HandleDelivery processes one JetStream delivery. A scheduler can log its errors
// and continue pulling. Successful effects and duplicates are acknowledged only after commit.
func HandleDelivery(ctx context.Context, db ConsumerStore, msg consumerMessage, effect Effect) error {
	meta, err := msg.Metadata()
	if err != nil {
		return fmt.Errorf("read event metadata: %w", err)
	}
	if meta == nil || meta.Stream != StreamName || consumerFilter(meta.Consumer) == "" || meta.Sequence.Stream == 0 || meta.NumDelivered == 0 {
		return errors.New("unexpected event delivery metadata")
	}
	delivery := Delivery{
		Event:    Event{ID: msg.Headers().Get(nats.MsgIdHdr), Subject: msg.Subject(), Payload: msg.Data()},
		Consumer: meta.Consumer, Sequence: meta.Sequence.Stream, Attempts: meta.NumDelivered, StoredAt: meta.Timestamp,
	}
	if !ids.Valid(delivery.ID) || !json.Valid(delivery.Payload) {
		return terminate(ctx, db, msg, delivery, "invalid_event")
	}
	var effectRan bool
	if failpoint.Enabled {
		// Capture fresh effects only. A durable duplicate can be acked on restart.
		apply := effect
		effect = func(ctx context.Context, tx pgx.Tx, event Event) error {
			effectRan = true
			return apply(ctx, tx, event)
		}
	}
	if err := db.Process(ctx, delivery.Consumer, delivery.Event, effect); err != nil {
		if ctx.Err() != nil {
			// The server will redeliver after its backoff, or emit an exhaustion advisory.
			return err
		}
		if delivery.Attempts >= MaxDeliveries {
			return errors.Join(err, terminate(ctx, db, msg, delivery, "effect_failed"))
		}
		return errors.Join(err, msg.NakWithDelay(deliveryBackoff[delivery.Attempts-1]))
	}
	if effectRan {
		failpoint.InjectFor("consumer.after_effect_before_ack", delivery.Consumer)
	}
	return msg.DoubleAck(ctx)
}

func terminate(ctx context.Context, db ConsumerStore, msg consumerMessage, delivery Delivery, reason string) error {
	if err := db.DeadLetter(ctx, delivery, reason); err != nil {
		return fmt.Errorf("persist dead letter: %w", err)
	}
	return msg.Term()
}
