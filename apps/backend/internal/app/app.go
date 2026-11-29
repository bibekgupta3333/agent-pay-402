package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

// Shutdown budget (D-49, architecture §6.1). Pods get terminationGracePeriodSeconds: 32,
// so DefaultDrainDelay (5 s) + DefaultShutdownTimeout (20 s HTTP drain) = 25 s leaves room to close clients.
const (
	DefaultDrainDelay      = 5 * time.Second
	DefaultShutdownTimeout = 20 * time.Second
	DefaultHeartbeat       = 30 * time.Second
)

// Migrator applies the embedded migrations and reports how many it applied.
// *store.Migrator satisfies it.
type Migrator interface {
	Migrate(ctx context.Context) (int, error)
}

// Deps are everything App needs. Config, Log, Clock, NewTicker and After are required.
type Deps struct {
	Config    config.Config // only the listen addresses are read here
	Log       *slog.Logger
	Clock     clock.Clock
	NewTicker TickerFactory
	// After waits for the D-49 drain delay; main passes time.After, tests a channel they control.
	After    func(time.Duration) <-chan time.Time
	Migrator Migrator // only used by ModeMigrate
	// ReadinessCheck runs on each /readyz of the api and gateway servers; main passes
	// the D-44 schema check (SchemaCheck). nil means readiness only tracks draining.
	ReadinessCheck httpapi.ReadinessCheck

	// Optional; zero means the default above.
	DrainDelay      time.Duration
	ShutdownTimeout time.Duration
	Heartbeat       time.Duration
	// NoDrainDelay skips step 1's wait (tests).
	NoDrainDelay bool
	// OnListen, if set, is called with each server's bound address (tests use :0).
	OnListen func(name, addr string)
}

// App runs one agentpayd mode.
type App struct {
	deps Deps
}

// New validates deps and fills in defaults.
func New(deps Deps) (*App, error) {
	switch {
	case deps.Log == nil:
		return nil, errors.New("app: nil Log")
	case deps.Clock == nil:
		return nil, errors.New("app: nil Clock")
	case deps.NewTicker == nil:
		return nil, errors.New("app: nil NewTicker")
	case deps.After == nil:
		return nil, errors.New("app: nil After")
	}
	if deps.NoDrainDelay {
		deps.DrainDelay = 0
	} else if deps.DrainDelay == 0 {
		deps.DrainDelay = DefaultDrainDelay
	}
	if deps.ShutdownTimeout == 0 {
		deps.ShutdownTimeout = DefaultShutdownTimeout
	}
	if deps.Heartbeat == 0 {
		deps.Heartbeat = DefaultHeartbeat
	}
	return &App{deps: deps}, nil
}

// runner is one long-running part of a mode.
type runner interface {
	Run(ctx context.Context) error
}

// Run runs mode until ctx is cancelled (or, for migrate, until migrations finish).
func (a *App) Run(ctx context.Context, mode Mode) error {
	switch mode {
	case ModeMigrate:
		return a.migrate(ctx)
	case ModeAPI:
		return runAll(ctx, a.server("api", a.deps.Config.APIAddr))
	case ModeGateway:
		return runAll(ctx, a.server("gateway", a.deps.Config.GatewayAddr))
	case ModeWorker:
		return runAll(ctx, a.worker())
	case ModeAll:
		return runAll(ctx,
			a.server("api", a.deps.Config.APIAddr),
			a.server("gateway", a.deps.Config.GatewayAddr),
			a.worker(),
		)
	default:
		return fmt.Errorf("%w: unknown mode %q", ErrUsage, mode)
	}
}

func (a *App) migrate(ctx context.Context) error {
	if a.deps.Migrator == nil {
		return errors.New("migrate: no migrator configured")
	}
	n, err := a.deps.Migrator.Migrate(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	a.deps.Log.InfoContext(ctx, "migrations done", "applied", n)
	return nil
}

// runAll runs every runner; the first failure cancels the others (errgroup).
func runAll(ctx context.Context, rs ...runner) error {
	g, gctx := errgroup.WithContext(ctx)
	for _, r := range rs {
		g.Go(func() error { return r.Run(gctx) })
	}
	return g.Wait()
}

func (a *App) server(name, addr string) *Server {
	ready := httpapi.NewReadiness()
	log := a.deps.Log.With("server", name)
	return &Server{
		name: name,
		addr: addr,
		handler: httpapi.NewRouter(httpapi.Deps{
			Log:   log,
			Clock: a.deps.Clock,
			Ready: ready,
			Check: a.deps.ReadinessCheck,
		}),
		ready:           ready,
		log:             log,
		drainDelay:      a.deps.DrainDelay,
		after:           a.deps.After,
		shutdownTimeout: a.deps.ShutdownTimeout,
		onListen:        a.deps.OnListen,
	}
}

func (a *App) worker() *Worker {
	return &Worker{
		log:       a.deps.Log.With("component", "worker"),
		clock:     a.deps.Clock,
		newTicker: a.deps.NewTicker,
		interval:  a.deps.Heartbeat,
	}
}
