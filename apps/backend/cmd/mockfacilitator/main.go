// Command mockfacilitator is the mock x402 facilitator and fake chain view (D-04) used by tests, compose and
// the demo. Logic lives in internal/mockfac; this file only wires real dependencies.
//
// Environment: MOCKFAC_ADDR (default :9002), MOCKFAC_SCENARIOS (default false; true binds POST /_scenario
// for fault tests), LOG_LEVEL (default info).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version"
)

const defaultAddr = ":9002"

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("mockfacilitator", version.String())
		return 0
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(env("LOG_LEVEL", "info"))); err != nil {
		fmt.Fprintf(os.Stderr, "mockfacilitator: LOG_LEVEL: %v\n", err)
		return 1
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})).
		With("service", "mockfacilitator")
	if level > slog.LevelDebug {
		gin.SetMode(gin.ReleaseMode)
	}

	scenarios, err := strconv.ParseBool(env("MOCKFAC_SCENARIOS", "false"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mockfacilitator: MOCKFAC_SCENARIOS: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	clk := clock.System{}
	ready := httpapi.NewReadiness()
	srv := &mockfac.Server{
		Addr: env("MOCKFAC_ADDR", defaultAddr),
		Handler: mockfac.NewRouter(mockfac.Deps{
			Log: log, Clock: clk, Ready: ready, Facilitator: mockfac.NewFacilitator(clk), Scenarios: scenarios,
		}),
		Ready: ready,
		Log:   log,
	}
	log.InfoContext(ctx, "mockfacilitator starting", "version", version.String(), "scenarios", scenarios)
	if err := srv.Run(ctx); err != nil {
		log.ErrorContext(ctx, "mockfacilitator failed", "err", err)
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
