package app_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
)

func TestModeDispatch(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    app.Command
		wantErr bool
	}{
		{"api", []string{"api"}, app.Command{Mode: app.ModeAPI}, false},
		{"gateway", []string{"gateway"}, app.Command{Mode: app.ModeGateway}, false},
		{"worker", []string{"worker"}, app.Command{Mode: app.ModeWorker}, false},
		{"all", []string{"all"}, app.Command{Mode: app.ModeAll}, false},
		{"migrate", []string{"migrate"}, app.Command{Mode: app.ModeMigrate}, false},
		{"--version", []string{"--version"}, app.Command{Version: true}, false},
		{"-version", []string{"-version"}, app.Command{Version: true}, false},
		{"-h", []string{"-h"}, app.Command{Help: true}, false},
		{"--help", []string{"--help"}, app.Command{Help: true}, false},
		{"help plus mode", []string{"--help", "api"}, app.Command{}, true},
		{"unknown", []string{"serve"}, app.Command{}, true},
		{"missing", nil, app.Command{}, true},
		{"empty string", []string{""}, app.Command{}, true},
		{"case sensitive", []string{"API"}, app.Command{}, true},
		{"two modes", []string{"api", "worker"}, app.Command{}, true},
		{"version plus mode", []string{"--version", "api"}, app.Command{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := app.ParseArgs(tt.args)
			if tt.wantErr {
				if !errors.Is(err, app.ErrUsage) {
					t.Fatalf("err = %v, want ErrUsage", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func fakeClock() *clock.Fake { return clock.NewFake(time.Unix(1_700_000_000, 0)) }

// randomPorts listens on loopback ports picked by the OS.
func randomPorts() config.Config {
	return config.Config{APIAddr: "127.0.0.1:0", GatewayAddr: "127.0.0.1:0", WorkerAddr: "127.0.0.1:0"}
}

// manualTicker only ticks when the test sends on ch.
type manualTicker struct {
	ch      chan time.Time
	mu      sync.Mutex
	stopped bool
}

func (m *manualTicker) C() <-chan time.Time { return m.ch }
func (m *manualTicker) Stop()               { m.mu.Lock(); m.stopped = true; m.mu.Unlock() }

type fakeMigrator struct {
	applied int
	err     error
}

func (f fakeMigrator) Migrate(context.Context) (int, error) { return f.applied, f.err }

func newApp(t *testing.T, ticker *manualTicker, onListen func(name, addr string), m app.Migrator) *app.App {
	t.Helper()
	gin.SetMode(gin.TestMode)
	a, err := app.New(app.Deps{
		Config:          randomPorts(),
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock:           fakeClock(),
		NewTicker:       func(time.Duration) app.Ticker { return ticker },
		After:           time.After,
		Migrator:        m,
		NoDrainDelay:    true,
		ShutdownTimeout: 2 * time.Second,
		OnListen:        onListen,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return a
}

// TestAllGracefulShutdown starts api + gateway + worker on random ports, checks /livez
// on all three, cancels the context (as SIGTERM would) and asserts Run returns promptly.
func TestAllGracefulShutdown(t *testing.T) {
	var mu sync.Mutex
	addrs := map[string]string{}
	listening := make(chan struct{}, 3)
	ticker := &manualTicker{ch: make(chan time.Time)}
	a := newApp(t, ticker, func(name, addr string) {
		mu.Lock()
		addrs[name] = addr
		mu.Unlock()
		listening <- struct{}{}
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, app.ModeAll) }()

	for range 3 {
		select {
		case <-listening:
		case err := <-done:
			t.Fatalf("Run returned early: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("servers did not start")
		}
	}
	ticker.ch <- time.Unix(0, 0) // the worker loop is running and consumes a tick

	mu.Lock()
	for _, name := range []string{"api", "gateway", "worker"} {
		for _, path := range []string{"/livez", "/readyz"} {
			resp, err := http.Get("http://" + addrs[name] + path)
			if err != nil {
				t.Fatalf("%s %s: %v", name, path, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s %s: status %d", name, path, resp.StatusCode)
			}
		}
	}
	mu.Unlock()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return within 3s of cancel")
	}
	ticker.mu.Lock()
	defer ticker.mu.Unlock()
	if !ticker.stopped {
		t.Fatal("worker did not stop its ticker")
	}
}

// TestReadinessFailsFirst proves D-49 step 1: after cancel, /readyz is 503 while the
// server still serves (/livez 200). The injected After blocks the drain until the test
// releases it, so the check does not depend on timing.
func TestReadinessFailsFirst(t *testing.T) {
	addrc := make(chan string, 1)
	release := make(chan time.Time)
	waited := make(chan time.Duration, 1)
	a, err := app.New(app.Deps{
		Config:     randomPorts(),
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock:      fakeClock(),
		NewTicker:  func(time.Duration) app.Ticker { return &manualTicker{ch: make(chan time.Time)} },
		After:      func(d time.Duration) <-chan time.Time { waited <- d; return release },
		DrainDelay: app.DefaultDrainDelay,
		OnListen:   func(_, addr string) { addrc <- addr },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, app.ModeAPI) }()
	base := "http://" + <-addrc

	code := func(path string) int {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := code("/readyz"); got != http.StatusOK {
		t.Fatalf("readyz before cancel: %d", got)
	}
	cancel()
	select {
	case d := <-waited:
		if d != app.DefaultDrainDelay {
			t.Fatalf("drain delay %v, want %v", d, app.DefaultDrainDelay)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not start draining after cancel")
	}
	// The drain is blocked on release, so these see the draining state.
	if got := code("/readyz"); got != http.StatusServiceUnavailable {
		t.Fatalf("readyz during drain: %d, want 503", got)
	}
	if got := code("/livez"); got != http.StatusOK {
		t.Fatalf("livez during drain: %d, want 200", got)
	}
	select {
	case err := <-done:
		t.Fatalf("Run returned before the drain delay ended: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the drain delay")
	}
}

// TestSchemaBehindNotReady proves D-44 end to end through a real server: with the
// schema behind the binary's latest migration, /readyz is 503 while /livez is 200.
func TestSchemaBehindNotReady(t *testing.T) {
	for _, tc := range []struct {
		name   string
		have   int
		latest int
		want   int // /readyz status
	}{
		{"behind", 0, 1, http.StatusServiceUnavailable},
		{"current", 1, 1, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addrc := make(chan string, 1)
			a, err := app.New(app.Deps{
				Config:    randomPorts(),
				Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
				Clock:     fakeClock(),
				NewTicker: func(time.Duration) app.Ticker { return &manualTicker{ch: make(chan time.Time)} },
				After:     time.After,
				ReadinessCheck: app.SchemaCheck(
					func(context.Context) (int, error) { return tc.have, nil }, tc.latest),
				NoDrainDelay: true,
				OnListen:     func(_, addr string) { addrc <- addr },
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx, app.ModeGateway) }()
			base := "http://" + <-addrc
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Errorf("Run: %v", err)
				}
			}()

			for path, want := range map[string]int{"/readyz": tc.want, "/livez": http.StatusOK} {
				resp, err := http.Get(base + path)
				if err != nil {
					t.Fatalf("GET %s: %v", path, err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != want {
					t.Fatalf("%s: got %d, want %d", path, resp.StatusCode, want)
				}
			}
		})
	}
}

// TestRunFailsWhenPortTaken proves one failing runner stops the whole group.
func TestRunFailsWhenPortTaken(t *testing.T) {
	addrc := make(chan string, 1)
	a := newApp(t, &manualTicker{ch: make(chan time.Time)}, func(_, addr string) { addrc <- addr }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { first <- a.Run(ctx, app.ModeAPI) }()
	taken := <-addrc
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-first:
			if err != nil {
				t.Errorf("first server: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("first server did not exit")
		}
	})

	b, err := app.New(app.Deps{
		Config:       config.Config{APIAddr: taken, GatewayAddr: "127.0.0.1:0", WorkerAddr: "127.0.0.1:0"},
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock:        fakeClock(),
		NewTicker:    func(time.Duration) app.Ticker { return &manualTicker{ch: make(chan time.Time)} },
		After:        time.After,
		NoDrainDelay: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Run(context.Background(), app.ModeAll) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("want listen error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("all mode kept running after the api listener failed")
	}
}

func TestMigrate(t *testing.T) {
	ticker := &manualTicker{ch: make(chan time.Time)}
	ctx := context.Background()

	if err := newApp(t, ticker, nil, fakeMigrator{applied: 1}).Run(ctx, app.ModeMigrate); err != nil {
		t.Fatalf("ok migrator: %v", err)
	}
	boom := errors.New("boom")
	if err := newApp(t, ticker, nil, fakeMigrator{err: boom}).Run(ctx, app.ModeMigrate); !errors.Is(err, boom) {
		t.Fatalf("failing migrator: got %v, want boom", err)
	}
	if err := newApp(t, ticker, nil, nil).Run(ctx, app.ModeMigrate); err == nil {
		t.Fatal("nil migrator: want error")
	}
}

func TestRunUnknownMode(t *testing.T) {
	a := newApp(t, &manualTicker{ch: make(chan time.Time)}, nil, nil)
	if err := a.Run(context.Background(), app.Mode("nope")); !errors.Is(err, app.ErrUsage) {
		t.Fatalf("got %v, want ErrUsage", err)
	}
}

func TestNewRequiresDeps(t *testing.T) {
	if _, err := app.New(app.Deps{}); err == nil {
		t.Fatal("want error for empty Deps")
	}
}
