package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"golang.org/x/sync/errgroup"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/adminpayments"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budgetapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/cache"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/facilitator"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/gateway"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ratelimit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/statsapi"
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
	Config    config.Config
	Log       *slog.Logger
	Clock     clock.Clock
	NewTicker TickerFactory
	// After waits for the D-49 drain delay; main passes time.After, tests a channel they control.
	After    func(time.Duration) <-chan time.Time
	Migrator Migrator // only used by ModeMigrate
	// PurgeExpiredKeys removes completed idempotency claims past retention (D-15).
	PurgeExpiredKeys func(context.Context) (int64, error)
	// RecoverPurchases advances abandoned purchase leases (D-14, D-17).
	RecoverPurchases func(context.Context) error
	// Reconciler independently polls UNKNOWN payments in worker and all mode.
	Reconciler runner
	// EventWorker submits outbox messages and consumes worker events.
	EventWorker *EventWorker
	// ReadinessCheck runs on each /readyz. Main passes
	// the D-44 schema check (SchemaCheck). nil means readiness only tracks draining.
	ReadinessCheck httpapi.ReadinessCheck
	// Registry holds every Prometheus metric of the process (D-34); nil means
	// NewRegistry(). In `all` mode api and gateway share it under different server labels.
	Registry *prometheus.Registry
	// AgentKeys resolves agent API keys for /v1 (D-20); main passes the Postgres lookup
	// (*agent.PostgresRepository). nil means RejectAllKeys: every agent request is 401.
	AgentKeys httpapi.AgentKeyLookup
	// Agents serves the /v1/admin/agents routes on the api server (D-20, D-21). nil leaves
	// them unmounted (404).
	Agents agent.Admin
	// Catalog serves GET /v1/services and /v1/admin/services on the api server (D-24).
	// nil leaves those routes unmounted (404).
	Catalog catalog.Repository
	// CatalogCache serves only the agent catalog list. nil reads the repository directly.
	CatalogCache cache.Cache
	// Facilitator verifies and settles x402 payments on the gateway server.
	// nil leaves paid routes unmounted (used by API-only deployments and tests).
	Facilitator facilitator.Facilitator
	// GatewayNonceClaims persist payer/nonce replay protection before forwarding paid requests.
	GatewayNonceClaims gateway.NonceClaims
	// Purchases serves POST /v1/purchases and GET /v1/purchases/:id on the api server.
	Purchases     purchase.API
	Budgets       *budgetapi.Handler
	Policies      *policyapi.Handler
	AdminPayments *adminpayments.Handler
	Stats         *statsapi.Handler
	// DemoRoutes registers sandbox-only admin routes when enabled.
	DemoRoutes func(*gin.RouterGroup)
	// PurchaseLimiter checks authenticated purchase POSTs. nil disables rate limiting.
	PurchaseLimiter ratelimit.Limiter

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
	deps    Deps
	metrics *httpapi.Metrics
	auth    *httpapi.Authenticator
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
	if deps.Registry == nil {
		deps.Registry = NewRegistry()
	}
	if deps.AgentKeys == nil {
		deps.AgentKeys = RejectAllKeys{}
	}
	metrics, err := httpapi.NewMetrics(deps.Registry, deps.Log)
	if err != nil {
		return nil, fmt.Errorf("app: metrics: %w", err)
	}
	return &App{
		deps:    deps,
		metrics: metrics,
		auth:    httpapi.NewAuthenticator(deps.AgentKeys, deps.Config.AdminToken),
	}, nil
}

// NewRegistry returns a Prometheus registry with the Go runtime and process collectors
// (D-34). It is never the global default registry, so tests stay isolated.
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return reg
}

// RejectAllKeys is the AgentKeyLookup used when no database is wired (unit tests): every
// key is unknown, so every /v1 agent request is 401. agentpayd uses the Postgres lookup by
// sha256(key) (D-20).
type RejectAllKeys struct{}

// LookupByKeyHash always reports an unknown key.
func (RejectAllKeys) LookupByKeyHash(context.Context, [32]byte) (httpapi.AgentPrincipal, error) {
	return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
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
		return runAll(ctx, a.apiServer())
	case ModeGateway:
		return runAll(ctx, a.gatewayServer())
	case ModeWorker:
		return a.runWithWorker(ctx)
	case ModeAll:
		return a.runWithWorker(ctx, a.apiServer(), a.gatewayServer())
	default:
		return fmt.Errorf("%w: unknown mode %q", ErrUsage, mode)
	}
}

func (a *App) runWithWorker(ctx context.Context, runners ...runner) error {
	runners = append(runners, a.worker(), a.workerServer())
	if a.deps.Reconciler != nil {
		runners = append(runners, a.deps.Reconciler)
	}
	if a.deps.EventWorker != nil {
		runners = append(runners, a.deps.EventWorker)
	}
	return runAll(ctx, runners...)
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

// apiServer serves the agent API (/v1, agent key) and admin API (/v1/admin, admin
// token) plus health and /metrics (D-20, D-34).
func (a *App) apiServer() *Server {
	return a.server("api", a.deps.Config.APIAddr, a.auth, func(rt *httpapi.Router) {
		if a.deps.Catalog != nil {
			catalog.NewHandler(a.deps.Catalog, a.deps.Config.GatewayPublicURL).
				WithListCache(a.catalogListCache()).Register(rt.Agent, rt.Admin)
		}
		if a.deps.Purchases != nil {
			purchase.NewHandler(a.deps.Purchases).Register(rt.Agent, a.purchaseMiddleware()...)
		}
		if a.deps.Budgets != nil {
			a.deps.Budgets.Register(rt.Agent, rt.Admin)
		}
		if a.deps.AdminPayments != nil {
			a.deps.AdminPayments.Register(rt.Admin)
		}
		if a.deps.Stats != nil {
			a.deps.Stats.Register(rt.Admin)
		}
		if a.deps.Policies != nil {
			a.deps.Policies.Register(rt.Admin)
		}
		if a.deps.DemoRoutes != nil && a.deps.Config.DemoMode && a.deps.Config.Facilitator == config.FacilitatorMock {
			a.deps.DemoRoutes(rt.Admin)
		}
		if a.deps.Agents != nil {
			agent.NewHandler(a.deps.Agents).Register(rt.Admin)
		}
	})
}

// gatewayServer has no /v1 groups: x402 payment is its only auth (D-03). It still
// serves health and /metrics.
func (a *App) gatewayServer() *Server {
	return a.server("gateway", a.deps.Config.GatewayAddr, nil, func(rt *httpapi.Router) {
		if a.deps.Catalog != nil && a.deps.Facilitator != nil && a.deps.GatewayNonceClaims != nil {
			gateway.NewHandler(gateway.Deps{
				Catalog: a.deps.Catalog, Facilitator: a.deps.Facilitator, Clock: a.deps.Clock,
				NonceClaims:      a.deps.GatewayNonceClaims,
				GatewayPublicURL: a.deps.Config.GatewayPublicURL,
			}).Register(rt.Engine)
		}
	})
}

// workerServer exposes probes and metrics alongside background processing.
func (a *App) workerServer() *Server {
	return a.server("worker", a.deps.Config.WorkerAddr, nil, nil)
}

// server builds one listener; mount adds the mode's handlers to the router.
func (a *App) server(name, addr string, auth *httpapi.Authenticator, mount func(*httpapi.Router)) *Server {
	ready := httpapi.NewReadiness()
	log := a.deps.Log.With("server", name)
	rt := httpapi.NewRouter(httpapi.Deps{
		Log:     log,
		Clock:   a.deps.Clock,
		Ready:   ready,
		Check:   a.deps.ReadinessCheck,
		Server:  name,
		Metrics: a.metrics,
		Auth:    auth,
	})
	if mount != nil {
		mount(rt)
	}
	return &Server{
		name:            name,
		addr:            addr,
		handler:         rt,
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
		purgeKeys: a.deps.PurgeExpiredKeys,
		recover:   a.deps.RecoverPurchases,
	}
}
