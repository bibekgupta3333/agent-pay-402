package outbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
)

const publishTimeout = 2 * time.Second

// RelayRepository leases events and updates individual delivery attempts.
// ClaimBatch must commit the claims before returning.
type RelayRepository interface {
	ClaimBatch(ctx context.Context, worker string, now time.Time, limit int) ([]Claim, error)
	MarkPublished(ctx context.Context, claim Claim, now time.Time) error
	RecordFailure(ctx context.Context, claim Claim, reason string) error
}

// Publisher sends an event and waits for the broker acknowledgement. A nil
// error means the event was acknowledged, including a duplicate acknowledgement.
type Publisher interface {
	Publish(ctx context.Context, subject string, payload []byte, messageID string) error
}

// Relay moves a committed batch of outbox events to the broker.
type Relay struct {
	repo   RelayRepository
	pub    Publisher
	clock  clock.Clock
	worker string
}

// NewRelay creates a relay for a named worker. The caller owns scheduling.
func NewRelay(repo RelayRepository, pub Publisher, clk clock.Clock, worker string) *Relay {
	return &Relay{repo: repo, pub: pub, clock: clk, worker: worker}
}

// RunOnce claims one batch and returns the number of rows marked published.
// A failed event leaves other claims eligible for processing in this batch.
func (r *Relay) RunOnce(ctx context.Context) (int, error) {
	claims, err := r.repo.ClaimBatch(ctx, r.worker, r.clock.Now(), MaxClaimBatch)
	if err != nil {
		return 0, fmt.Errorf("claim events for relay: %w", err)
	}
	var published int
	var failures []error
	for _, claim := range claims {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if err := r.deliver(ctx, claim); err != nil {
			failures = append(failures, err)
			continue
		}
		published++
	}
	return published, errors.Join(failures...)
}

func (r *Relay) deliver(ctx context.Context, claim Claim) error {
	remaining := claim.ClaimedUntil.Sub(r.clock.Now())
	if remaining <= 0 {
		return fmt.Errorf("lease expired before publishing event %s: %w", claim.ID, ErrClaimLost)
	}

	// The claim transaction has committed. Bound the broker call by the remaining lease.
	pubCtx, cancel := context.WithTimeout(ctx, min(publishTimeout, remaining))
	err := r.pub.Publish(pubCtx, "agentpay.events."+string(claim.Type), claim.Payload, claim.ID)
	cancel()
	if err != nil {
		publishErr := fmt.Errorf("publish outbox event %s: %w", claim.ID, err)
		return errors.Join(publishErr, r.repo.RecordFailure(ctx, claim, err.Error()))
	}

	// If the mark fails, leave the lease in place. A later attempt will use the
	// same message ID, so JetStream can deduplicate within the configured window.
	return r.repo.MarkPublished(ctx, claim, r.clock.Now())
}
