// Command agentpayd is the AgentPay process: one image, run as api, gateway,
// worker, all, or the one-shot migrate subcommand (D-01). Logic lives in internal/app;
// this file only wires real dependencies.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version"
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

	cfg := app.LoadConfig(os.LookupEnv)
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.SlogLevel()}))
	if !cfg.Debug() {
		gin.SetMode(gin.ReleaseMode)
	}

	a, err := app.New(app.Deps{
		Config:    cfg,
		Log:       log.With("mode", string(cmd.Mode)),
		Clock:     realClock{}, // TODO: replace with clock.Real once internal/clock lands.
		NewTicker: newTicker,
		After:     time.After,
		Migrator:  notWiredMigrator{}, // TODO: replace with internal/store's migrator.
	})
	if err != nil {
		log.Error("startup failed", "err", err)
		return 1
	}

	// D-49: SIGTERM/SIGINT start the graceful shutdown order.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("agentpayd starting", "mode", cmd.Mode, "version", version.String())
	if err := a.Run(ctx, cmd.Mode); err != nil {
		log.Error("agentpayd failed", "mode", cmd.Mode, "err", err)
		return 1
	}
	log.Info("agentpayd stopped", "mode", cmd.Mode)
	return 0
}

// realClock is a stand-in for internal/clock until that package lands (D-32).
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// stdTicker adapts *time.Ticker to app.Ticker.
type stdTicker struct{ t *time.Ticker }

func (s stdTicker) C() <-chan time.Time { return s.t.C }
func (s stdTicker) Stop()               { s.t.Stop() }

func newTicker(d time.Duration) app.Ticker { return stdTicker{time.NewTicker(d)} }

// notWiredMigrator is a placeholder until internal/store's migration runner lands.
type notWiredMigrator struct{}

func (notWiredMigrator) Migrate(context.Context) error {
	return errors.New("not wired yet") // App.Run reports it as "migrate: not wired yet", exit 1.
}
