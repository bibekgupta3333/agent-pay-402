package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
)

// Ticker is the part of *time.Ticker the worker uses, so tests can drive ticks.
type Ticker interface {
	C() <-chan time.Time
	Stop()
}

// TickerFactory makes a Ticker. main injects one backed by time.NewTicker.
type TickerFactory func(d time.Duration) Ticker

const (
	idempotencySweepInterval = time.Hour
	purchaseRecoveryInterval = 15 * time.Second
)

// Worker runs the background tasks for worker and all mode.
type Worker struct {
	log       *slog.Logger
	clock     clock.Clock
	newTicker TickerFactory
	interval  time.Duration
	purgeKeys func(context.Context) (int64, error)
	recover   func(context.Context) error
}

// Run logs a heartbeat and periodically purges expired keys until ctx is canceled.
func (w *Worker) Run(ctx context.Context) error {
	t := w.newTicker(w.interval)
	defer t.Stop()
	var expiry <-chan time.Time
	var recovery <-chan time.Time
	if w.purgeKeys != nil {
		sweep := w.newTicker(idempotencySweepInterval)
		defer sweep.Stop()
		expiry = sweep.C()
		w.purgeExpired(ctx)
	}
	if w.recover != nil {
		retry := w.newTicker(purchaseRecoveryInterval)
		defer retry.Stop()
		recovery = retry.C()
		w.recoverExpiredPurchases(ctx)
	}
	w.log.Info("worker started", "interval", w.interval)
	for {
		select {
		case <-ctx.Done():
			w.log.Info("worker stopped")
			return nil
		case <-t.C():
			w.log.Info("worker heartbeat", "now", w.clock.Now())
		case <-expiry:
			w.purgeExpired(ctx)
		case <-recovery:
			w.recoverExpiredPurchases(ctx)
		}
	}
}

func (w *Worker) recoverExpiredPurchases(ctx context.Context) {
	recoveryCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := w.recover(recoveryCtx); err != nil && ctx.Err() == nil {
		w.log.WarnContext(ctx, "purchase recovery failed", "err", err)
	}
}

func (w *Worker) purgeExpired(ctx context.Context) {
	sweepCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	count, err := w.purgeKeys(sweepCtx)
	if err != nil && ctx.Err() == nil {
		w.log.WarnContext(ctx, "idempotency expiry purge failed", "err", err)
	} else if count > 0 {
		w.log.InfoContext(ctx, "expired idempotency keys removed", "count", count)
	}
}
