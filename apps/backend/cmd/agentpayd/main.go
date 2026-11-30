// Command agentpayd is the AgentPay process: one image, run as api, gateway,
// worker, all, or the one-shot migrate, audit and demo subcommands (D-01). Logic lives in internal/app;
// this file only wires real dependencies.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/rpc"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/adminpayments"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budgetapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/cache"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/facilitator"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/gateway"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ratelimit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/signer"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/statsapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

func main() { os.Exit(run()) }

func run() int {
	cmd, err := app.ParseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentpayd: %v\n\n%s", err, app.Usage)
		return 2
	}
	if cmd.Help {
		fmt.Print(app.Usage)
		return 0
	}
	if cmd.Version {
		fmt.Println("agentpayd", version.String())
		return 0
	}
	switch cmd.Mode {
	case app.ModeAudit:
		return runAudit()
	case app.ModeDemo:
		return runDemo()
	case app.ModeRelay:
		return runRepublish(cmd.RepublishSince)
	case app.ModeReport:
		return runReport(cmd.ReportDay)
	}

	// Config errors never echo secret values (internal/config), so printing them is safe.
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentpayd: config: %v\n", err)
		return 1
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel})).
		With("mode", string(cmd.Mode))
	if cfg.LogLevel > slog.LevelDebug {
		gin.SetMode(gin.ReleaseMode)
	}

	// D-49: SIGTERM/SIGINT start the graceful shutdown order.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// cfg is logged only through its redacting LogValue.
	log.InfoContext(ctx, "agentpayd starting", "version", version.String(), "config", cfg)

	deps := app.Deps{
		Config:    cfg,
		Log:       log,
		Clock:     clock.System{},
		NewTicker: newTicker,
		After:     time.After,
		Registry:  app.NewRegistry(), // D-34: one non-global registry per process
	}
	if cmd.Mode == app.ModeGateway || cmd.Mode == app.ModeAll {
		pay, err := facilitator.NewHTTPClient(cfg.FacilitatorURL, facilitator.HTTPClientOptions{Logger: log})
		if err != nil {
			log.ErrorContext(ctx, "facilitator client", "err", err)
			return 1
		}
		deps.Facilitator = pay
	}
	var statsCache cache.Cache
	if cmd.Mode == app.ModeAPI || cmd.Mode == app.ModeAll || cmd.Mode == app.ModeWorker {
		opts, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			// Parser errors can contain the input URL and its credentials.
			log.ErrorContext(ctx, "invalid REDIS_URL")
			return 1
		}
		opts.ContextTimeoutEnabled = true
		opts.MaxRetries = -1 // a retried Lua check can consume a second token
		opts.DialerRetries = 1
		client := redis.NewClient(opts) // connect lazily so Redis is never required for startup
		defer func() {
			if err := client.Close(); err != nil {
				log.WarnContext(ctx, "close Redis client", "err", err)
			}
		}()
		statsCache = cache.NewRedisCache(client)
		if cmd.Mode != app.ModeWorker {
			deps.PurchaseLimiter = ratelimit.NewRedisLimiter(client)
			deps.CatalogCache = statsCache
		}
	}
	pool, err := store.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.ErrorContext(ctx, "open database", "err", err)
		return 1
	}
	defer pool.Close()
	if cmd.Mode == app.ModeAPI || cmd.Mode == app.ModeAll {
		deps.AdminPayments = adminpayments.NewHandler(pool)
		deps.Stats = statsapi.NewHandler(pool, deps.Clock, deps.CatalogCache)
	}
	deps.Catalog = catalog.NewPostgresRepository(pool) // D-24: read-only, seeded by migration
	var chain *reconcile.RPCReader
	if cmd.Mode == app.ModeAPI || cmd.Mode == app.ModeWorker || cmd.Mode == app.ModeAll {
		httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		client, err := rpc.DialOptions(ctx, cfg.ChainRPCURL, rpc.WithHTTPClient(httpClient))
		if err != nil {
			log.ErrorContext(ctx, "configure CHAIN_RPC_URL")
			return 1
		}
		defer client.Close()
		defer httpClient.CloseIdleConnections()
		chain = reconcile.NewRPCReader(chainRPC{client}, 0)
	}

	migrator := store.NewMigrator(pool, migrations.FS, log)
	latest, err := migrator.LatestVersion()
	if err != nil {
		log.ErrorContext(ctx, "read embedded migrations", "err", err)
		return 1
	}
	deps.Migrator = migrator
	deps.ReadinessCheck = app.SchemaCheck(schemaVersion(pool), latest)
	db := store.New(pool)
	var agentDeps agent.ServiceDeps
	if cmd.Mode != app.ModeWorker {
		if cmd.Mode == app.ModeGateway || cmd.Mode == app.ModeAll {
			deps.GatewayNonceClaims = gateway.NewPostgresNonceClaims(pool)
		}
		agents := agent.NewPostgresRepository(pool)
		deps.AgentKeys = agents // D-20: agent keys are looked up by sha256(key)
		agentDeps = agent.ServiceDeps{
			Tx: db, Repo: agents, MasterKey: cfg.MasterKey, // D-21: seals each wallet key
			Clock: deps.Clock, Rand: rand.Reader, Log: log,
		}
		deps.Agents, err = agent.NewService(agentDeps)
		if err != nil {
			log.ErrorContext(ctx, "agent service", "err", err)
			return 1
		}
	}

	if err := configurePurchases(cmd.Mode, db, &deps, chain, agentDeps, statsCache); err != nil {
		log.ErrorContext(ctx, "configure purchases", "err", err)
		return 1
	}
	a, err := app.New(deps)
	if err != nil {
		log.ErrorContext(ctx, "startup failed", "err", err)
		return 1
	}
	if err := a.Run(ctx, cmd.Mode); err != nil {
		log.ErrorContext(ctx, "agentpayd failed", "err", err)
		return 1
	}
	log.InfoContext(ctx, "agentpayd stopped")
	return 0
}

func configurePurchases(mode app.Mode, db *store.Store, deps *app.Deps, chain *reconcile.RPCReader, agents agent.ServiceDeps, statsCache cache.Cache) error {
	if mode != app.ModeAPI && mode != app.ModeAll && mode != app.ModeWorker {
		return nil
	}
	pool := db.Pool()
	paymentSigner, err := signer.NewEncryptedSigner(signer.NewPostgresKeyStore(pool), deps.Config.MasterKey, deps.Log)
	if err != nil {
		return err
	}
	processor, err := purchase.NewX402Processor(deps.Catalog, paymentSigner, &http.Client{Timeout: 30 * time.Second},
		deps.Clock, deps.Config.GatewayInternalURL, rand.Reader)
	if err != nil {
		return err
	}
	keys := idempotency.New(db, deps.Clock)
	budgets := budget.New(ledger.New(pool), deps.Clock)
	paymentStore := purchase.NewFinancialPostgres(pool, budgets, keys).WithPolicy(
		func(ctx context.Context, tx pgx.Tx, agentID string, amount money.Amount) (policy.Decision, error) {
			return policyapi.Evaluate(ctx, tx, agentID, amount, deps.Clock.Now())
		},
	)
	financial := purchase.NewFinancialService(paymentStore, keys,
		purchase.NewPostgresRepository(pool), deps.Catalog, processor, deps.Clock, rand.Reader)
	financial.SetSubmissionBlockReader(func(ctx context.Context) (uint64, error) {
		block, err := chain.ConfirmedBlock(ctx)
		return block.Number, err
	})
	if mode == app.ModeAPI || mode == app.ModeAll {
		deps.Purchases = financial
		deps.Budgets = budgetapi.NewHandlerWithClock(db, budgets, keys, deps.Clock)
		deps.Policies = policyapi.NewHandler(pool, deps.Clock)
		if deps.Config.DemoMode && deps.Config.Facilitator == config.FacilitatorMock {
			if err := configureDemo(deps, db, budgets, agents); err != nil {
				return err
			}
		}
	}
	if mode == app.ModeWorker || mode == app.ModeAll {
		deps.PurgeExpiredKeys = keys.PurgeExpired
		deps.RecoverPurchases = financial.Recover
		reconciler := reconcile.NewService(reconcile.NewPostgresRepository(pool, budgets), chain, deps.Clock, deps.Log)
		deps.Reconciler = reconciler
		deps.EventWorker, err = app.NewEventWorker(pool, deps.Config.NATSURL, deps.Clock, deps.Log, deps.Registry, statsCache, reconciler.Notify, rand.Text())
		if err != nil {
			return err
		}
	}
	return nil
}

// chainRPC keeps provider URLs and response bodies out of logs and retry metadata.
type chainRPC struct{ *rpc.Client }

func (c chainRPC) CallContext(ctx context.Context, result any, method string, args ...any) error {
	err := c.Client.CallContext(ctx, result, method, args...)
	var urlErr *url.Error
	var httpErr rpc.HTTPError
	var rpcErr rpc.Error
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.As(err, &urlErr):
		return errors.New("chain RPC transport failed")
	case errors.As(err, &httpErr):
		return fmt.Errorf("chain RPC HTTP status %d", httpErr.StatusCode)
	case errors.As(err, &rpcErr):
		return fmt.Errorf("chain RPC error code %d", rpcErr.ErrorCode())
	default:
		return err
	}
}

func schemaVersion(pool *pgxpool.Pool) func(context.Context) (int, error) {
	return func(ctx context.Context) (int, error) { return store.SchemaVersion(ctx, pool) }
}

// stdTicker adapts *time.Ticker to app.Ticker.
type stdTicker struct{ t *time.Ticker }

func (s stdTicker) C() <-chan time.Time { return s.t.C }
func (s stdTicker) Stop()               { s.t.Stop() }

func newTicker(d time.Duration) app.Ticker { return stdTicker{time.NewTicker(d)} }
