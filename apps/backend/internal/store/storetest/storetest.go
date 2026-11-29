// Package storetest gives integration tests a throwaway, fully migrated Postgres database.
// Only _test.go files import it.
package storetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

// MigratedDB creates a fresh database on DATABASE_URL's server, applies every embedded
// migration and drops the database when the test ends. Without DATABASE_URL the test is skipped.
func MigratedDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url, ok := os.LookupEnv("DATABASE_URL")
	if !ok || url == "" {
		t.Skip("DATABASE_URL not set; run `make test-integration` or start Postgres and export DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := store.NewPool(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(admin.Close)

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "it_" + hex.EncodeToString(b)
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
