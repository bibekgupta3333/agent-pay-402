package outbox_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox"
)

type publishFunc func(context.Context, string, []byte, string) error

func (f publishFunc) Publish(ctx context.Context, subject string, payload []byte, messageID string) error {
	return f(ctx, subject, payload, messageID)
}

type relayRepo struct {
	claims     []outbox.Claim
	claimErr   error
	failureErr error
	calls      []string
	failedWith string
}

func (r *relayRepo) ClaimBatch(_ context.Context, worker string, now time.Time, limit int) ([]outbox.Claim, error) {
	r.calls = append(r.calls, fmt.Sprintf("claim:%s:%d:%d", worker, now.Unix(), limit))
	return r.claims, r.claimErr
}

func (r *relayRepo) MarkPublished(ctx context.Context, claim outbox.Claim, now time.Time) error {
	r.calls = append(r.calls, fmt.Sprintf("mark:%s:%d", claim.ID, now.Unix()))
	return ctx.Err()
}

func (r *relayRepo) RecordFailure(_ context.Context, claim outbox.Claim, reason string) error {
	r.calls = append(r.calls, "failure:"+claim.ID)
	r.failedWith = reason
	return r.failureErr
}

func TestRelayKeepsPublishingAfterBrokerError(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clk := clock.NewFake(now)
	brokerErr := errors.New("puback timed out")
	dbErr := errors.New("cannot release claim")
	repo := &relayRepo{
		claims: []outbox.Claim{
			unitClaim("event-a", now.Add(outbox.ClaimLease)),
			unitClaim("event-b", now.Add(outbox.ClaimLease)),
		},
		failureErr: dbErr,
	}
	pub := publishFunc(func(ctx context.Context, subject string, payload []byte, messageID string) error {
		repo.calls = append(repo.calls, "publish:"+messageID)
		if subject != "agentpay.events.payment.unknown" || string(payload) != `{"amount":"50000"}` {
			t.Errorf("unexpected publish: subject = %q, payload = %q", subject, payload)
		}
		if deadline, ok := ctx.Deadline(); !ok || deadline.Sub((clock.System{}).Now()) > 2*time.Second {
			t.Error("publish has no deadline within two seconds")
		}
		if messageID == "event-a" {
			return brokerErr
		}
		clk.Advance(time.Second)
		return nil
	})

	n, err := outbox.NewRelay(repo, pub, clk, "worker-a").RunOnce(t.Context())
	if n != 1 || !errors.Is(err, brokerErr) || !errors.Is(err, dbErr) {
		t.Fatalf("RunOnce = %d, %v, want one mark and both errors", n, err)
	}
	want := []string{"claim:worker-a:1800000000:100", "publish:event-a", "failure:event-a", "publish:event-b", "mark:event-b:1800000001"}
	if !reflect.DeepEqual(repo.calls, want) || repo.failedWith != brokerErr.Error() {
		t.Fatalf("calls = %v, failure = %q, want %v and %q", repo.calls, repo.failedWith, want, brokerErr)
	}
}

func TestRelaySkipsExpiredClaim(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clk := clock.NewFake(now)
	repo := &relayRepo{claims: []outbox.Claim{unitClaim("event", now)}}
	pub := publishFunc(func(context.Context, string, []byte, string) error {
		t.Fatal("published an expired claim")
		return nil
	})
	n, err := outbox.NewRelay(repo, pub, clk, "worker-a").RunOnce(t.Context())
	if n != 0 || !errors.Is(err, outbox.ErrClaimLost) || len(repo.calls) != 1 {
		t.Fatalf("RunOnce = %d, %v, calls = %v, want only the claim call and ErrClaimLost", n, err, repo.calls)
	}
}

func TestRelayDoesNotPublishAfterClaimError(t *testing.T) {
	errClaim := errors.New("commit rejected")
	repo := &relayRepo{claimErr: errClaim}
	pub := publishFunc(func(context.Context, string, []byte, string) error {
		t.Fatal("published after an unsuccessful claim transaction")
		return nil
	})
	n, err := outbox.NewRelay(repo, pub, clock.NewFake(time.Unix(0, 0)), "worker-a").RunOnce(t.Context())
	if n != 0 || !errors.Is(err, errClaim) || len(repo.calls) != 1 {
		t.Fatalf("RunOnce = %d, %v, calls = %v, want only the claim call and its error", n, err, repo.calls)
	}
}

func unitClaim(id string, expires time.Time) outbox.Claim {
	return outbox.Claim{
		Event:     outbox.Event{ID: id, Type: outbox.PaymentUnknown, Payload: []byte(`{"amount":"50000"}`)},
		ClaimedBy: "worker-a", ClaimedUntil: expires, PublishAttempts: 1,
	}
}
