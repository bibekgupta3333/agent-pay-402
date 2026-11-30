package relayjetstream_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox/relayjetstream"
)

var _ outbox.Publisher = (*relayjetstream.Publisher)(nil)

type brokerReply struct {
	ack *jetstream.PubAck
	err error
}

func (b brokerReply) Publish(context.Context, string, []byte, ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	return b.ack, b.err
}

func TestPublishRequiresAcknowledgement(t *testing.T) {
	brokerErr := errors.New("broker unavailable")
	for _, tc := range []struct {
		name    string
		reply   brokerReply
		wantErr bool
	}{
		{name: "acknowledged", reply: brokerReply{ack: &jetstream.PubAck{Stream: events.StreamName}}},
		{name: "duplicate", reply: brokerReply{ack: &jetstream.PubAck{Stream: events.StreamName, Duplicate: true}}},
		{name: "missing", wantErr: true},
		{name: "wrong stream", reply: brokerReply{ack: &jetstream.PubAck{Stream: "OTHER"}}, wantErr: true},
		{name: "publish error", reply: brokerReply{err: brokerErr}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := relayjetstream.New(tc.reply).Publish(t.Context(), "agentpay.events.payment.denied", []byte("{}"), "event-id")
			if (err != nil) != tc.wantErr || (tc.reply.err != nil && !errors.Is(err, tc.reply.err)) {
				t.Fatalf("Publish = %v, want error: %v", err, tc.wantErr)
			}
		})
	}
}
