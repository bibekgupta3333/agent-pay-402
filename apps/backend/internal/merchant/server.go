package merchant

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

// DefaultShutdownTimeout bounds the in-flight drain on SIGTERM. D-49: it must finish
// inside the 32 s pod grace period, so a request still sleeping on a long ?delay_ms= is
// cut off rather than holding the pod past SIGKILL.
const DefaultShutdownTimeout = 28 * time.Second

// Server runs the merchant's HTTP listener until its context is cancelled, then
// marks itself not ready and drains in-flight requests (the D-49 order, without the
// drain delay: nothing routes to the demo merchant by readiness except compose).
type Server struct {
	Addr            string
	Handler         http.Handler
	Ready           *httpapi.Readiness
	Log             *slog.Logger
	ShutdownTimeout time.Duration     // zero means DefaultShutdownTimeout
	OnListen        func(addr string) // optional; tests listen on :0
}

// Run serves until ctx is cancelled and returns nil after a clean shutdown.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return fmt.Errorf("merchant: listen %s: %w", s.Addr, err)
	}
	srv := &http.Server{
		Handler:           s.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	s.Ready.Set(true)
	s.Log.Info("server listening", "addr", ln.Addr().String())
	if s.OnListen != nil {
		s.OnListen(ln.Addr().String())
	}

	select {
	case err := <-errc:
		s.Ready.Set(false)
		return fmt.Errorf("merchant: serve: %w", err)
	case <-ctx.Done():
	}

	s.Ready.Set(false)
	timeout := s.ShutdownTimeout
	if timeout == 0 {
		timeout = DefaultShutdownTimeout
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
		return fmt.Errorf("merchant: shutdown: %w", err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("merchant: serve: %w", err)
	}
	s.Log.Info("server stopped")
	return nil
}
