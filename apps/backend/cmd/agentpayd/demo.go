package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/demo"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

func configureDemo(deps *app.Deps, db *store.Store, budgets *budget.Repository, agents agent.ServiceDeps) error {
	host, port, err := net.SplitHostPort(deps.Config.APIAddr)
	if err != nil || port == "" || port == "0" {
		return fmt.Errorf("demo needs API_ADDR with a fixed port")
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	apiURL := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}
	buyer, err := demo.NewHTTPBuyer(apiURL.String(), &http.Client{Timeout: 35 * time.Second})
	if err != nil {
		return err
	}
	mock, err := demo.NewMockController(deps.Config.FacilitatorURL, &http.Client{Timeout: 5 * time.Second})
	if err != nil {
		return err
	}
	backend, err := demo.NewPostgresBackend(db, budgets, agents)
	if err != nil {
		return err
	}
	service, err := demo.New(deps.Config.DemoMode, backend, buyer, deps.Clock, agents.Rand)
	if err != nil {
		return err
	}
	service.WithSettlementTimeout(mock, backend)
	deps.DemoRoutes = service.Register
	deps.PurchaseLimiter = service.WithDemoBurst(deps.PurchaseLimiter)
	return nil
}

func runDemo() int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	baseURL := os.Getenv("AGENTPAY_BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:18080"
	}
	client := &http.Client{Timeout: 110 * time.Second}
	defer client.CloseIdleConnections()
	if err := demo.RunCLI(ctx, baseURL, os.Getenv("AGENTPAY_ADMIN_TOKEN"), client, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
