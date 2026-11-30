package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/cache"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox/relayjetstream"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/statsapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

const (
	eventPollInterval = time.Second
	statsSnapshotKey  = "stats:payment-events:v1"
	statsSnapshotTTL  = 30 * time.Second
)

// EventWorker runs the relay and durable consumers only in worker and all modes.
type EventWorker struct {
	pool      *pgxpool.Pool
	natsURL   string
	clock     clock.Clock
	log       *slog.Logger
	outbox    *outbox.Repository
	audit     *events.AuditRepository
	stats     cache.Cache
	dashboard *statsapi.Handler
	wake      func()
	pending   prometheus.Gauge
	workerID  string
}

// NewEventWorker registers backlog metrics and defers connecting to NATS until Run.
func NewEventWorker(pool *pgxpool.Pool, url string, clk clock.Clock, log *slog.Logger,
	registry *prometheus.Registry, stats cache.Cache, wake func(), workerID string,
) (*EventWorker, error) {
	pending := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "agentpay_outbox_pending",
		Help: "Outbox events with no committed publish acknowledgement.",
	})
	if err := registry.Register(pending); err != nil {
		return nil, fmt.Errorf("register outbox backlog metric: %w", err)
	}
	return &EventWorker{
		pool: pool, natsURL: url, clock: clk, log: log, outbox: outbox.New(pool),
		audit: events.NewAuditRepository(store.New(pool)), stats: stats, wake: wake,
		dashboard: statsapi.NewHandler(pool, clk, stats),
		pending:   pending, workerID: workerID,
	}, nil
}

// Run retries NATS startup and broker sessions without affecting HTTP availability.
func (w *EventWorker) Run(ctx context.Context) error {
	return runAll(ctx, runTask(w.sampleBacklog), runTask(w.runBroker))
}

type runTask func(context.Context) error

func (f runTask) Run(ctx context.Context) error { return f(ctx) }

func (w *EventWorker) sampleBacklog(ctx context.Context) error {
	return eventTicker(ctx, func(ctx context.Context) {
		queryCtx, cancel := context.WithTimeout(ctx, eventPollInterval)
		defer cancel()
		var count int64
		if err := w.pool.QueryRow(queryCtx, "SELECT count(*) FROM outbox_events WHERE published_at IS NULL").Scan(&count); err != nil {
			if ctx.Err() == nil {
				w.log.WarnContext(ctx, "read outbox backlog", "err", err)
			}
			return
		}
		w.pending.Set(float64(count))
	})
}

func (w *EventWorker) runBroker(ctx context.Context) error {
	for ctx.Err() == nil {
		conn, err := nats.Connect(w.natsURL, nats.Timeout(eventPollInterval),
			nats.MaxReconnects(-1), nats.ReconnectWait(eventPollInterval))
		if err != nil {
			// NATS connection errors can include configured endpoints.
			w.log.WarnContext(ctx, "NATS connection unavailable, retrying")
		} else {
			err = w.runSession(ctx, conn)
			conn.Close()
			if err != nil && ctx.Err() == nil {
				w.log.WarnContext(ctx, "event worker session interrupted", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(eventPollInterval):
		}
	}
	return nil
}

func (w *EventWorker) runSession(ctx context.Context, conn *nats.Conn) error {
	js, err := jetstream.New(conn)
	if err != nil {
		return err
	}
	initCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := events.EnsureStream(initCtx, js); err != nil {
		return err
	}
	source, err := js.Stream(initCtx, events.StreamName)
	if err != nil {
		return err
	}
	failures, err := events.EnsureFailureConsumer(initCtx, js)
	if err != nil {
		return err
	}
	group, groupCtx := errgroup.WithContext(ctx)
	relay := outbox.NewRelay(w.outbox, relayjetstream.New(js), w.clock, w.workerID)
	consumers := []struct {
		name   string
		effect events.Effect
		after  func(context.Context)
	}{
		{events.ReconcileConsumer, events.ScheduleReconciliation, func(context.Context) { w.wake() }},
		{events.StatsConsumer, events.RefreshPaymentStats, w.cacheSnapshot},
		{events.AuditConsumer, w.audit.RecordEvent, nil},
	}
	// Provision all durables before starting any pulls.
	pulls := make([]jetstream.Consumer, len(consumers))
	for i, spec := range consumers {
		consumer, err := events.EnsureConsumer(initCtx, js, spec.name)
		if err != nil {
			return err
		}
		pulls[i] = consumer
	}
	cancel()

	group.Go(func() error {
		return eventTicker(groupCtx, func(ctx context.Context) {
			if conn.IsConnected() {
				if _, err := relay.RunOnce(ctx); err != nil && ctx.Err() == nil {
					w.log.WarnContext(ctx, "outbox relay batch failed", "err", err)
				}
			}
		})
	})
	group.Go(func() error {
		return w.pull(groupCtx, failures, "dead-letter-audit", func(ctx context.Context, msg jetstream.Msg) error {
			return events.HandleExhausted(ctx, w.audit, source, msg)
		})
	})
	for i, spec := range consumers {
		group.Go(func() error {
			return w.pull(groupCtx, pulls[i], spec.name, func(ctx context.Context, msg jetstream.Msg) error {
				if err := events.HandleDelivery(ctx, w.audit, msg, spec.effect); err != nil {
					return err
				}
				if spec.after != nil {
					spec.after(ctx)
				}
				return nil
			})
		})
	}
	return group.Wait()
}

func (w *EventWorker) pull(ctx context.Context, consumer jetstream.Consumer, name string, handle func(context.Context, jetstream.Msg) error) error {
	msgs, err := consumer.Messages(jetstream.PullMaxMessages(1))
	if err != nil {
		return fmt.Errorf("start %s pull: %w", name, err)
	}
	defer msgs.Stop()
	for ctx.Err() == nil {
		msg, err := msgs.Next(jetstream.NextContext(ctx))
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("pull %s: %w", name, err)
		}
		deliveryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = handle(deliveryCtx, msg)
		cancel()
		if err != nil && ctx.Err() == nil {
			w.log.WarnContext(ctx, "event delivery failed", "consumer", name, "err", err)
		}
	}
	return nil
}

func (w *EventWorker) cacheSnapshot(ctx context.Context) {
	if w.stats == nil {
		return
	}
	for _, days := range []int{statsapi.DefaultDays, 30, statsapi.MaxDays} {
		if err := w.dashboard.Refresh(ctx, days); err != nil && ctx.Err() == nil {
			w.log.WarnContext(ctx, "refresh dashboard aggregates", "days", days, "err", err)
		}
	}
	var snapshot []byte
	if err := w.pool.QueryRow(ctx, "SELECT snapshot FROM payment_event_stats WHERE singleton").Scan(&snapshot); err != nil {
		if !errors.Is(err, context.Canceled) {
			w.log.WarnContext(ctx, "read payment stats snapshot", "err", err)
		}
		return
	}
	redisCtx, cancel := context.WithTimeout(ctx, redisCallTimeout)
	defer cancel()
	if err := w.stats.Set(redisCtx, statsSnapshotKey, snapshot, statsSnapshotTTL); err != nil {
		w.log.WarnContext(ctx, "cache payment stats snapshot", "err", err)
	}
}

func eventTicker(ctx context.Context, run func(context.Context)) error {
	ticker := time.NewTicker(eventPollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		run(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}
