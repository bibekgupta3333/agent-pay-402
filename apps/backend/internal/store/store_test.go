package store

import (
	"context"
	"testing"
	"time"
)

func TestPoolConfigCapsConnectTimeout(t *testing.T) {
	cases := map[string]time.Duration{
		"postgres://u@h/db":                     ConnectTimeout,
		"postgres://u@h/db?connect_timeout=3":   3 * time.Second,
		"postgres://u@h/db?connect_timeout=600": ConnectTimeout,
	}
	for url, want := range cases {
		cfg, err := poolConfig(url, ConnectTimeout)
		if err != nil {
			t.Fatalf("%s: %v", url, err)
		}
		if got := cfg.ConnConfig.ConnectTimeout; got != want {
			t.Errorf("%s: ConnectTimeout = %v, want %v", url, got, want)
		}
	}
}

// TestNewPoolFailsFastOnBlackholedHost proves the timeouts bound startup: without them, a
// black-holed address waits for the OS TCP connect timeout (75 s or more).
func TestNewPoolFailsFastOnBlackholedHost(t *testing.T) {
	if testing.Short() {
		t.Skip("dials a non-routable address")
	}
	// 10.255.255.1 is private and normally unrouted: SYNs are dropped and nothing answers.
	// If the network rejects it outright instead, the test still passes (fast failure).
	const url = "postgres://u@10.255.255.1:5432/db?sslmode=disable"
	done := make(chan error, 1)
	go func() {
		pool, err := newPool(context.Background(), url, 300*time.Millisecond)
		if pool != nil {
			pool.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("newPool succeeded against a non-routable address")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("newPool ignored the connect timeout")
	}
}
