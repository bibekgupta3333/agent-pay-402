package mockfac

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

// DefaultShutdownTimeout bounds the in-flight drain on SIGTERM, inside the 32 s pod grace period (D-49).
const DefaultShutdownTimeout = 28 * time.Second

// Server runs the mock's HTTP listener until its context is cancelled, then marks itself not ready and
// drains in-flight requests.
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
		return fmt.Errorf("mockfac: listen %s: %w", s.Addr, err)
	}
	// ReadTimeout bounds a slow body as well as slow headers; bodies are at most MaxBodyBytes.
	srv := &http.Server{
		Handler: s.Handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 60 * time.Second,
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
		return fmt.Errorf("mockfac: serve: %w", err)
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
		return fmt.Errorf("mockfac: shutdown: %w", err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("mockfac: serve: %w", err)
	}
	s.Log.Info("server stopped")
	return nil
}
