package merchant_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/merchant"
)

func TestServerServesAndShutsDown(t *testing.T) {
	ready := httpapi.NewReadiness()
	addrc := make(chan string, 1)
	srv := &merchant.Server{
		Addr:     "127.0.0.1:0",
		Handler:  newRouter(t, &fakeAfter{}),
		Ready:    ready,
		Log:      slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnListen: func(a string) { addrc <- a },
	}
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- srv.Run(ctx) }()

	var addr string
	select {
	case addr = <-addrc:
	case err := <-errc:
		t.Fatalf("Run: %v", err)
	}
	if !ready.Ready() {
		t.Fatal("not ready after listening")
	}
	resp, err := http.Get("http://" + addr + merchant.PathMarketData + "?ticker=MSFT")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("Run after cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if ready.Ready() {
		t.Fatal("still ready after shutdown")
	}
}

func TestServerListenError(t *testing.T) {
	srv := &merchant.Server{
		Addr:    "256.0.0.1:1",
		Handler: http.NotFoundHandler(),
		Ready:   httpapi.NewReadiness(),
		Log:     slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}
	if err := srv.Run(context.Background()); err == nil {
		t.Fatal("want a listen error")
	}
}
