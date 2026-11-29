package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
)

// PostgresRepository reads and writes agents and their API key hashes. Wallets belong to
// signer.PostgresKeyStore; this repository only reads their address.
type PostgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository panics on a nil pool (a wiring bug).
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	if pool == nil {
		panic("agent.NewPostgresRepository: nil pool")
	}
	return &PostgresRepository{pool: pool}
}

// newAgent is one agent row plus its first key, written by insert.
type newAgent struct {
	ID        string
	KeyID     string
	Name      string
	KeyHash   [32]byte
	KeyPrefix string
	Now       time.Time
}

// uniqueViolation is SQLSTATE 23505; agentsNameKey is the unique index on lower(name).
const (
	uniqueViolation = "23505"
	agentsNameKey   = "agents_name_lower"
)

// insert writes the agent row and its key hash on tx. A taken name is ErrNameTaken.
func (r *PostgresRepository) insert(ctx context.Context, tx pgx.Tx, a newAgent) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO agents (id, name, created_at, updated_at) VALUES ($1, $2, $3, $3)`, a.ID, a.Name, a.Now)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation && pgErr.ConstraintName == agentsNameKey {
		return ErrNameTaken
	}
	if err != nil {
		return fmt.Errorf("insert agent: %w", err)
	}
	// D-20: only the hash and a display prefix are stored; the key itself never reaches Postgres.
	if _, err := tx.Exec(ctx,
		`INSERT INTO agent_api_keys (id, agent_id, key_hash, prefix, created_at) VALUES ($1, $2, $3, $4, $5)`,
		a.KeyID, a.ID, a.KeyHash[:], a.KeyPrefix, a.Now); err != nil {
		return fmt.Errorf("insert api key: %w", err)
	}
	return nil
}

// selectAgent reads agents a joined with their wallet w; scanAgent reads its columns.
const selectAgent = `
SELECT a.id::text, a.name, a.status, a.version, COALESCE(w.address, ''), a.created_at, a.updated_at
FROM agents a LEFT JOIN wallets w ON w.agent_id = a.id`

func scanAgent(row pgx.Row) (Agent, error) {
	var a Agent
	var status string
	if err := row.Scan(&a.ID, &a.Name, &status, &a.Version, &a.WalletAddress, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return Agent{}, err
	}
	a.Status = Status(status)
	a.CreatedAt, a.UpdatedAt = a.CreatedAt.UTC(), a.UpdatedAt.UTC()
	return a, nil
}

// Get returns one agent, or ErrNotFound. A malformed ID is ErrNotFound without a query.
func (r *PostgresRepository) Get(ctx context.Context, id string) (Agent, error) {
	return r.get(ctx, r.pool, id)
}

// queryRower is a pool or a transaction.
type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (r *PostgresRepository) get(ctx context.Context, q queryRower, id string) (Agent, error) {
	if !ids.Valid(id) {
		return Agent{}, ErrNotFound
	}
	a, err := scanAgent(q.QueryRow(ctx, selectAgent+" WHERE a.id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, fmt.Errorf("get agent: %w", err)
	}
	return a, nil
}
