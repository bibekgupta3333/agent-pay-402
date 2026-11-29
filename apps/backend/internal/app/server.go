package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

// Server runs one HTTP listener with the D-49 shutdown order.
type Server struct {
	name            string
	addr            string
	handler         http.Handler
	ready           *httpapi.Readiness
	log             *slog.Logger
	drainDelay      time.Duration
	after           func(time.Duration) <-chan time.Time
	shutdownTimeout time.Duration
	onListen        func(name, addr string)
}

// Run listens on the configured address, serves until ctx is cancelled, then:
// 1. turns /readyz to 503 and waits drainDelay so endpoints stop routing to us,
// 2. calls http.Server.Shutdown with shutdownTimeout to drain in-flight requests.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("%s: listen %s: %w", s.name, s.addr, err)
	}
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	s.ready.Set(true)
	s.log.Info("server listening", "addr", ln.Addr().String())
	if s.onListen != nil {
		s.onListen(s.name, ln.Addr().String())
	}

	select {
	case err := <-errc: // Serve failed before shutdown was asked for.
		s.ready.Set(false)
		return fmt.Errorf("%s: serve: %w", s.name, err)
	case <-ctx.Done():
	}

	// D-49 step 1: fail readiness, keep serving while the change propagates.
	s.ready.Set(false)
	s.log.Info("server draining", "drain_delay", s.drainDelay)
	if s.drainDelay > 0 {
		<-s.after(s.drainDelay)
	}

	// D-49 step 2: stop accepting and drain in-flight requests within the budget.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
		return fmt.Errorf("%s: shutdown: %w", s.name, err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("%s: serve: %w", s.name, err)
	}
	s.log.Info("server stopped")
	return nil
}
