package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/audit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

func runAudit() int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		fmt.Fprintln(os.Stderr, "agentpayd audit: DATABASE_URL is required")
		return 1
	}
	pool, err := store.NewPool(ctx, databaseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd audit: database connection failed")
		return 1
	}
	defer pool.Close()

	violations, err := audit.Check(ctx, pool)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentpayd audit: %v\n", err)
		return 1
	}
	if len(violations) == 0 {
		fmt.Println("audit: INV-1 through INV-6 passed")
		return 0
	}
	for _, violation := range violations {
		fmt.Fprintln(os.Stderr, violation)
	}
	return 1
}
