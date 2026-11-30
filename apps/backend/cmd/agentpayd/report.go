package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/rpc"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/report"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

func runReport(day time.Time) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		fmt.Fprintln(os.Stderr, "agentpayd report: DATABASE_URL is required")
		return 1
	}
	rpcURL := os.Getenv("CHAIN_RPC_URL")
	endpoint, err := url.Parse(rpcURL)
	if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		endpoint.User != nil || endpoint.Fragment != "" {
		fmt.Fprintln(os.Stderr, "agentpayd report: CHAIN_RPC_URL must explicitly name an HTTP(S) endpoint")
		return 1
	}
	if day.IsZero() {
		day = (clock.System{}).Now().AddDate(0, 0, -1)
	}

	db, err := store.NewPool(ctx, databaseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd report: database connection failed")
		return 1
	}
	defer db.Close()

	var migrated bool
	if err := db.QueryRow(ctx, "SELECT to_regclass('reconciliation_runs') IS NOT NULL AND to_regclass('reconciliation_results') IS NOT NULL").
		Scan(&migrated); err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd report: could not check the report schema")
		return 1
	}
	if !migrated {
		fmt.Fprintln(os.Stderr, "agentpayd report: apply the daily reconciliation report migration first")
		return 1
	}

	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer httpClient.CloseIdleConnections()
	client, err := rpc.DialOptions(ctx, rpcURL, rpc.WithHTTPClient(httpClient))
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd report: configure CHAIN_RPC_URL")
		return 1
	}
	defer client.Close()

	result, err := report.Run(ctx, report.NewPostgres(db), report.NewChain(chainRPC{client}, 0), day)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentpayd report: %v\n", err)
		return 1
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	if err := out.Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd report: could not print the report")
		return 1
	}
	if len(result.Mismatches) > 0 {
		return 1
	}
	return 0
}
