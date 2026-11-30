package events

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const unitEventID = "0193a0b0-0000-7000-8000-000000000501"

type fakeMessage struct {
	attempts uint64
	id       string
	action   string
	delay    time.Duration
}

func (m *fakeMessage) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{
		Stream: StreamName, Consumer: AuditConsumer, NumDelivered: m.attempts,
		Sequence: jetstream.SequencePair{Stream: 1}, Timestamp: time.Unix(1_800_000_000, 0),
	}, nil
}
func (*fakeMessage) Subject() string        { return "agentpay.events.payment.settled" }
func (*fakeMessage) Data() []byte           { return []byte(`{"state":"SETTLED"}`) }
func (m *fakeMessage) Headers() nats.Header { return nats.Header{nats.MsgIdHdr: []string{m.id}} }
func (m *fakeMessage) DoubleAck(context.Context) error {
	m.action = "ack"
	return nil
}
func (m *fakeMessage) NakWithDelay(delay time.Duration) error {
	m.action, m.delay = "nak", delay
	return nil
}
func (m *fakeMessage) Term() error {
	m.action = "term"
	return nil
}

type fakeAudit struct {
	msg        *fakeMessage
	processErr error
	dlqErr     error
	processed  int
	reason     string
}

func (s *fakeAudit) Process(context.Context, string, Event, Effect) error {
	if s.msg.action != "" {
		return errors.New("broker action preceded database transaction")
	}
	s.processed++
	return s.processErr
}

func (s *fakeAudit) DeadLetter(_ context.Context, _ Delivery, reason string) error {
	if s.msg.action != "" {
		return errors.New("broker action preceded dead-letter write")
	}
	s.reason = reason
	return s.dlqErr
}

func TestHandleDeliveryAcknowledgementAndBackoff(t *testing.T) {
	failed := errors.New("effect failed")
	dbUnavailable := errors.New("database unavailable")
	for _, tc := range []struct {
		name       string
		message    fakeMessage
		processErr error
		dlqErr     error
		action     string
		delay      time.Duration
		reason     string
		processed  int
	}{
		{name: "commit before ack", message: fakeMessage{id: unitEventID, attempts: 1}, action: "ack", processed: 1},
		{name: "first retry", message: fakeMessage{id: unitEventID, attempts: 1}, processErr: failed, action: "nak", delay: 30 * time.Second, processed: 1},
		{name: "last retry", message: fakeMessage{id: unitEventID, attempts: 7}, processErr: failed, action: "nak", delay: 8 * time.Minute, processed: 1},
		{name: "eighth failure", message: fakeMessage{id: unitEventID, attempts: 8}, processErr: failed, action: "term", reason: "effect_failed", processed: 1},
		{name: "failed DLQ insert", message: fakeMessage{id: unitEventID, attempts: 8}, processErr: failed, dlqErr: dbUnavailable, reason: "effect_failed", processed: 1},
		{name: "malformed event ID", message: fakeMessage{id: "bad-id", attempts: 1}, action: "term", reason: "invalid_event"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := tc.message
			db := &fakeAudit{msg: &msg, processErr: tc.processErr, dlqErr: tc.dlqErr}
			err := HandleDelivery(t.Context(), db, &msg, nil)
			if (tc.processErr == nil && tc.dlqErr == nil && err != nil) ||
				(tc.processErr != nil && !errors.Is(err, tc.processErr)) ||
				(tc.dlqErr != nil && !errors.Is(err, tc.dlqErr)) {
				t.Fatalf("HandleDelivery error = %v", err)
			}
			if msg.action != tc.action || msg.delay != tc.delay || db.reason != tc.reason || db.processed != tc.processed {
				t.Fatalf("action = %q, delay = %v, reason = %q, process calls = %d", msg.action, msg.delay, db.reason, db.processed)
			}
		})
	}
}

type fakeAdvisory struct{ acknowledged bool }

func (*fakeAdvisory) Subject() string { return maxDeliverySubject + AuditConsumer }
func (*fakeAdvisory) Data() []byte {
	return []byte(`{"type":"io.nats.jetstream.advisory.v1.max_deliver","id":"advisory-id","timestamp":"2026-11-29T00:00:00Z","stream":"AGENTPAY_EVENTS","consumer":"audit-sink","stream_seq":42,"deliveries":8}`)
}
func (m *fakeAdvisory) DoubleAck(context.Context) error {
	m.acknowledged = true
	return nil
}

type missingSource struct{}

func (missingSource) GetMsg(context.Context, uint64, ...jetstream.GetMsgOpt) (*jetstream.RawStreamMsg, error) {
	return nil, jetstream.ErrMsgNotFound
}

type deadLetterFunc func(context.Context, Delivery, string) error

func (f deadLetterFunc) DeadLetter(ctx context.Context, d Delivery, reason string) error {
	return f(ctx, d, reason)
}

func TestHandleExhaustedWithoutSourceRetriesAuditBeforeAck(t *testing.T) {
	msg := &fakeAdvisory{}
	auditErr := errors.New("audit store unavailable")
	write := deadLetterFunc(func(_ context.Context, d Delivery, reason string) error {
		if msg.acknowledged || d.AdvisoryID != "advisory-id" || d.ID != "" || d.Sequence != 42 ||
			d.Attempts != 8 || reason != "source_unavailable" {
			t.Fatalf("unexpected dead-letter metadata or acknowledgement: %+v, %s, %t", d, reason, msg.acknowledged)
		}
		return auditErr
	})
	if err := HandleExhausted(t.Context(), write, missingSource{}, msg); !errors.Is(err, auditErr) || msg.acknowledged {
		t.Fatalf("first HandleExhausted = %v, ack = %t, want failed audit and no ack", err, msg.acknowledged)
	}
	auditErr = nil
	if err := HandleExhausted(t.Context(), write, missingSource{}, msg); err != nil || !msg.acknowledged {
		t.Fatalf("retried HandleExhausted = %v, ack = %t, want committed audit and ack", err, msg.acknowledged)
	}
}
