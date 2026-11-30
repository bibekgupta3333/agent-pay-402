package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/outbox/relayjetstream"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

func runRepublish(since time.Time) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		fmt.Fprintln(os.Stderr, "agentpayd relay: DATABASE_URL is required")
		return 1
	}
	natsURL := strings.TrimSpace(os.Getenv("NATS_URL"))
	if natsURL == "" {
		natsURL = config.DefaultNATSURL
	}

	pool, err := store.NewPool(ctx, databaseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd relay: database connection failed")
		return 1
	}
	defer pool.Close()
	conn, err := nats.Connect(natsURL, nats.Timeout(3*time.Second))
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd relay: NATS connection failed")
		return 1
	}
	defer conn.Close()

	js, err := jetstream.New(conn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentpayd relay: could not create JetStream client")
		return 1
	}
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = events.EnsureStream(setup, js)
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentpayd relay: %v\n", err)
		return 1
	}

	acked, err := outbox.New(pool).RepublishSince(ctx, relayjetstream.New(js), since)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentpayd relay: replay stopped after %d acknowledgements: %v\n", acked, err)
		return 1
	}
	fmt.Printf("relay: acknowledged %d replayed events since %s\n", acked, since.Format(time.RFC3339Nano))
	return 0
}
