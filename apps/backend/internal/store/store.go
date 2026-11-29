package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ConnectTimeout bounds each new connection and the startup ping, so an unreachable or
// black-holed database fails startup in seconds instead of waiting for the OS TCP timeout.
const ConnectTimeout = 10 * time.Second

// NewPool opens a pgx connection pool and pings it once so a bad URL fails at startup.
// A shorter connect_timeout in the URL is kept; an unset or longer one becomes ConnectTimeout.
func NewPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return newPool(ctx, url, ConnectTimeout)
}

// poolConfig parses url and caps the per-connection dial timeout at timeout.
func poolConfig(url string, timeout time.Duration) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if cfg.ConnConfig.ConnectTimeout <= 0 || cfg.ConnConfig.ConnectTimeout > timeout {
		cfg.ConnConfig.ConnectTimeout = timeout
	}
	return cfg, nil
}

func newPool(ctx context.Context, url string, timeout time.Duration) (*pgxpool.Pool, error) {
	cfg, err := poolConfig(url, timeout)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// Store owns the pool and runs transactions.
type Store struct {
	pool *pgxpool.Pool
}

// New wraps an open pool. The caller keeps ownership of closing it.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Pool exposes the pool for read-only queries outside a transaction.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// SchemaVersion returns the highest applied migration version, or 0 if none (D-44 readiness).
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	return SchemaVersion(ctx, s.pool)
}

// txOptions: D-31, READ COMMITTED plus conditional updates and row locks; SERIALIZABLE is not needed.
var txOptions = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}

// WithTx runs fn in one transaction. It commits if fn returns nil, and rolls back if fn
// returns an error, panics or exits the goroutine; a panic is re-raised after the rollback (D-31).
func (s *Store) WithTx(ctx context.Context, fn func(pgx.Tx) error) (err error) {
	tx, err := s.pool.BeginTx(ctx, txOptions)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	// Rollback must run even if ctx is already cancelled.
	rollbackCtx := context.WithoutCancel(ctx)
	// finished is set once fn returned normally and we committed or rolled back. If fn panics or
	// calls runtime.Goexit (t.FailNow), finished stays false and the deferred rollback runs.
	finished := false
	defer func() {
		if finished {
			return
		}
		p := recover()
		_ = tx.Rollback(rollbackCtx)
		if p != nil {
			panic(p)
		}
	}()

	if err := fn(tx); err != nil {
		finished = true
		if rbErr := tx.Rollback(rollbackCtx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			return errors.Join(err, fmt.Errorf("rollback: %w", rbErr))
		}
		return err
	}
	finished = true
	if err := tx.Commit(ctx); err != nil { // pgx rolls back on a failed commit
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}
