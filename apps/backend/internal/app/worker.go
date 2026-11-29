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

// Worker is the worker-mode loop. For now it only logs a heartbeat; the outbox relay,
// NATS consumers, reconciler and restart sweep plug in here in later milestones.
type Worker struct {
	log       *slog.Logger
	clock     clock.Clock
	newTicker TickerFactory
	interval  time.Duration
}

// Run logs a heartbeat on every tick and returns nil when ctx is cancelled (D-49:
// there is no in-flight work yet, so stopping is immediate).
func (w *Worker) Run(ctx context.Context) error {
	t := w.newTicker(w.interval)
	defer t.Stop()
	w.log.Info("worker started", "interval", w.interval)
	for {
		select {
		case <-ctx.Done():
			w.log.Info("worker stopped")
			return nil
		case <-t.C():
			w.log.Info("worker heartbeat", "now", w.clock.Now())
		}
	}
}
