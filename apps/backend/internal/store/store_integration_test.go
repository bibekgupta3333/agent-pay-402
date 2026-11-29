//go:build integration

// Integration tests need Postgres. `make test-integration` sets
// DATABASE_URL=postgres://agentpay:agentpay@localhost:15432/agentpay?sslmode=disable (compose stack).
// Each test creates and drops its own throwaway database, so the target database is left untouched.
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"runtime"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

// freshDB creates an empty database for one test and drops it afterwards.
func freshDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url, ok := os.LookupEnv("DATABASE_URL")
	if !ok || url == "" {
		t.Skip("DATABASE_URL not set; run `make test-integration` or start Postgres and export DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := NewPool(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(admin.Close)

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "store_test_" + hex.EncodeToString(b)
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
	return pool
}

func count(t *testing.T, q Querier, sql string) int {
	t.Helper()
	var n int
	if err := q.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func TestWithTxCommitsAndRollsBack(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	s := New(pool)
	if _, err := pool.Exec(ctx, "CREATE TABLE t (id INT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	insert := func(id int) func(pgx.Tx) error {
		return func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "INSERT INTO t VALUES ($1)", id)
			return err
		}
	}

	t.Run("commit", func(t *testing.T) {
		if err := s.WithTx(ctx, insert(1)); err != nil {
			t.Fatal(err)
		}
		if n := count(t, pool, "SELECT count(*) FROM t WHERE id = 1"); n != 1 {
			t.Fatalf("committed rows = %d, want 1", n)
		}
	})

	t.Run("read committed", func(t *testing.T) {
		err := s.WithTx(ctx, func(tx pgx.Tx) error {
			var level string
			if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&level); err != nil {
				return err
			}
			if level != "read committed" {
				t.Errorf("isolation = %q, want read committed (D-31)", level)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("error rolls back", func(t *testing.T) {
		boom := errors.New("boom")
		err := s.WithTx(ctx, func(tx pgx.Tx) error {
			if err := insert(2)(tx); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want boom", err)
		}
		if n := count(t, pool, "SELECT count(*) FROM t WHERE id = 2"); n != 0 {
			t.Fatalf("rows after error = %d, want 0", n)
		}
	})

	t.Run("panic rolls back and re-panics", func(t *testing.T) {
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = s.WithTx(ctx, func(tx pgx.Tx) error {
				if err := insert(3)(tx); err != nil {
					return err
				}
				panic("kaboom")
			})
		}()
		if recovered != "kaboom" {
			t.Fatalf("recovered = %v, want kaboom re-panicked", recovered)
		}
		if n := count(t, pool, "SELECT count(*) FROM t WHERE id = 3"); n != 0 {
			t.Fatalf("rows after panic = %d, want 0", n)
		}
		// The pool must still be usable: the panicked tx's connection was returned cleanly.
		if err := s.WithTx(ctx, insert(4)); err != nil {
			t.Fatalf("tx after panic: %v", err)
		}
	})

	t.Run("goexit rolls back", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = s.WithTx(ctx, func(tx pgx.Tx) error {
				if err := insert(5)(tx); err != nil {
					return err
				}
				runtime.Goexit() // what t.FailNow does inside a transaction
				return nil
			})
		}()
		<-done
		if n := count(t, pool, "SELECT count(*) FROM t WHERE id = 5"); n != 0 {
			t.Fatalf("rows after Goexit = %d, want 0", n)
		}
		// Uncommitted rows are invisible anyway; the real proof is that no session is left holding
		// the transaction open.
		if n := count(t, pool, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND state = 'idle in transaction'`); n != 0 {
			t.Fatalf("%d sessions left idle in transaction after Goexit", n)
		}
	})
}

func TestMigrateFresh(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	s := New(pool)
	if v, err := s.SchemaVersion(ctx); err != nil || v != 0 {
		t.Fatalf("SchemaVersion before migrate = %d, %v; want 0, nil", v, err)
	}

	m := NewMigrator(pool, migrations.FS, nil)
	n, err := m.Migrate(ctx)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	latest, err := m.LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if n != latest {
		t.Fatalf("applied %d, want %d", n, latest)
	}
	if v, err := s.SchemaVersion(ctx); err != nil || v != latest {
		t.Fatalf("SchemaVersion = %d, %v; want %d", v, err, latest)
	}
	if c := count(t, pool, "SELECT count(*) FROM pg_extension WHERE extname = 'pgcrypto'"); c != 1 {
		t.Fatal("0001_init did not create pgcrypto")
	}
}

func TestMigrateIdempotent(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	fsys := fstest.MapFS{
		"0001_a.sql": {Data: []byte("CREATE TABLE a (id INT);")},
		"0002_b.sql": {Data: []byte("CREATE TABLE b (id INT); INSERT INTO b VALUES (1);")},
	}
	m := NewMigrator(pool, fsys, nil)
	if n, err := m.Migrate(ctx); err != nil || n != 2 {
		t.Fatalf("first Migrate = %d, %v; want 2", n, err)
	}
	if n, err := m.Migrate(ctx); err != nil || n != 0 {
		t.Fatalf("second Migrate = %d, %v; want 0", n, err)
	}

	// A new file is picked up on the next run.
	fsys["0003_c.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE c (id INT);")}
	if n, err := m.Migrate(ctx); err != nil || n != 1 {
		t.Fatalf("third Migrate = %d, %v; want 1", n, err)
	}

	// Concurrent runners serialise on the advisory lock; together they apply 0004 exactly once.
	fsys["0004_d.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE d (id INT);")}
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		total int
	)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := NewMigrator(pool, fsys, nil).Migrate(ctx)
			if err != nil {
				t.Errorf("concurrent Migrate: %v", err)
			}
			mu.Lock()
			total += n
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != 1 {
		t.Fatalf("concurrent runs applied %d migrations, want 1", total)
	}
	if c := count(t, pool, "SELECT count(*) FROM b"); c != 1 {
		t.Fatalf("0002 ran %d times, want 1", c)
	}
	if v, err := SchemaVersion(ctx, pool); err != nil || v != 4 {
		t.Fatalf("SchemaVersion = %d, %v; want 4", v, err)
	}
}

func TestMigrateRefusesEditedFile(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	fsys := fstest.MapFS{"0001_a.sql": {Data: []byte("CREATE TABLE a (id INT);")}}
	if _, err := NewMigrator(pool, fsys, nil).Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	fsys["0001_a.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE a (id BIGINT);")}
	fsys["0002_b.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE b (id INT);")}
	n, err := NewMigrator(pool, fsys, nil).Migrate(ctx)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("err = %v, want ErrChecksumMismatch", err)
	}
	if n != 0 {
		t.Fatalf("applied %d after refusal, want 0", n)
	}
	if c := count(t, pool, "SELECT count(*) FROM pg_tables WHERE tablename = 'b'"); c != 0 {
		t.Fatal("0002 was applied despite an edited 0001")
	}
}

func TestMigrateFailedFileLeavesNoRow(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	fsys := fstest.MapFS{
		"0001_a.sql":   {Data: []byte("CREATE TABLE a (id INT);")},
		"0002_bad.sql": {Data: []byte("CREATE TABLE half (id INT); SELECT * FROM missing_table;")},
	}
	n, err := NewMigrator(pool, fsys, nil).Migrate(ctx)
	if err == nil || n != 1 {
		t.Fatalf("Migrate = %d, %v; want 1 and an error", n, err)
	}
	if v, _ := SchemaVersion(ctx, pool); v != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", v)
	}
	if c := count(t, pool, "SELECT count(*) FROM pg_tables WHERE tablename = 'half'"); c != 0 {
		t.Fatal("failed migration left a partial table: not run in one transaction")
	}
}
