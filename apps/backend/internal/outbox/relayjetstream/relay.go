// Package relayjetstream adapts synchronous JetStream publication to the outbox relay.
package relayjetstream

import (
	"context"
	"errors"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
)

// JetStream accepts synchronous publishes and returns their acknowledgements.
type JetStream interface {
	Publish(context.Context, string, []byte, ...jetstream.PublishOpt) (*jetstream.PubAck, error)
}

// Publisher waits for acknowledgements from the AgentPay event stream.
type Publisher struct {
	js JetStream
}

// New wraps a caller-owned JetStream client.
func New(js JetStream) *Publisher {
	return &Publisher{js: js}
}

// Publish sets the stable event ID as Nats-Msg-Id and waits for a PubAck.
func (p *Publisher) Publish(ctx context.Context, subject string, payload []byte, messageID string) error {
	ack, err := p.js.Publish(ctx, subject, payload,
		jetstream.WithMsgID(messageID), jetstream.WithExpectStream(events.StreamName))
	if err != nil {
		return err
	}
	if ack == nil || ack.Stream != events.StreamName {
		return errors.New("missing acknowledgement from the expected event stream")
	}
	return nil
}
