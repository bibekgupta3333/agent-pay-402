//go:build integration

// Integration tests need Postgres. `make test-integration` sets DATABASE_URL to the compose
// stack; each test migrates its own throwaway database and drops it afterwards.
package catalog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

// migratedDB creates a fresh database, applies every embedded migration and drops it on cleanup.
func migratedDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url, ok := os.LookupEnv("DATABASE_URL")
	if !ok || url == "" {
		t.Skip("DATABASE_URL not set; run `make test-integration`")
	}
	ctx := context.Background()
	admin, err := store.NewPool(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(admin.Close)

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "catalog_test_" + hex.EncodeToString(b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	t.Cleanup(func() {
		pool.Close()
		if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Logf("drop %s: %v", name, err)
		}
	})
	if _, err := store.NewMigrator(pool, migrations.FS, nil).Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

// TestSeedPrices: D-24's five demo prices, read back exactly in atomic units (D-08).
func TestSeedPrices(t *testing.T) {
	pool := migratedDB(t)
	want := map[string]money.Amount{
		"/paid/market-data":    50000,
		"/paid/fundamentals":   100000,
		"/paid/news":           20000,
		"/paid/sentiment":      150000,
		"/paid/premium-report": 800000,
	}
	rows, err := pool.Query(context.Background(), "SELECT gateway_path, price FROM services")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]money.Amount{}
	for rows.Next() {
		var path string
		var price int64
		if err := rows.Scan(&path, &price); err != nil {
			t.Fatal(err)
		}
		got[path] = money.Amount(price)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("seeded %d services, want %d: %v", len(got), len(want), got)
	}
	for path, price := range want {
		if got[path] != price {
			t.Errorf("%s price = %s, want %s", path, got[path], price)
		}
	}
}

// TestSeedRejectsMainnet: the network CHECK makes testnet-only a database fact (D-06).
func TestSeedRejectsMainnet(t *testing.T) {
	pool := migratedDB(t)
	_, err := pool.Exec(context.Background(),
		"UPDATE services SET network = 'eip155:8453' WHERE gateway_path = '/paid/news'")
	if err == nil {
		t.Fatal("a mainnet network was accepted")
	}
}
