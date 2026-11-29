// Command demo-merchant is the demo seller's upstream: five canned data APIs behind
// the AgentPay gateway (D-24). Logic lives in internal/merchant; this file only wires
// real dependencies.
//
// Environment: MERCHANT_ADDR (default :9001), LOG_LEVEL (default info).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/merchant"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version"
)

const defaultAddr = ":9001"

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("demo-merchant", version.String())
		return 0
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(env("LOG_LEVEL", "info"))); err != nil {
		fmt.Fprintf(os.Stderr, "demo-merchant: LOG_LEVEL: %v\n", err)
		return 1
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})).
		With("service", "demo-merchant")
	if level > slog.LevelDebug {
		gin.SetMode(gin.ReleaseMode)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ready := httpapi.NewReadiness()
	srv := &merchant.Server{
		Addr: env("MERCHANT_ADDR", defaultAddr),
		Handler: merchant.NewRouter(merchant.Deps{
			Log: log, Clock: clock.System{}, Ready: ready, After: time.After,
		}),
		Ready: ready,
		Log:   log,
	}
	log.InfoContext(ctx, "demo-merchant starting", "version", version.String())
	if err := srv.Run(ctx); err != nil {
		log.ErrorContext(ctx, "demo-merchant failed", "err", err)
		return 1
	}
	return 0
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
