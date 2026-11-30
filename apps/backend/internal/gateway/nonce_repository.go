package gateway

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// NonceClaims prevents a payer from replaying a signed payment authorization.
// A claim stays durable after a successful upstream response and is released only
// when the gateway knows the upstream did not return a successful response.
type NonceClaims interface {
	Claim(ctx context.Context, payer, nonce string) (bool, error)
	Release(ctx context.Context, payer, nonce string) error
}

// Querier is the small pgx surface used by PostgresNonceClaims. *pgxpool.Pool
// satisfies this interface.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PostgresNonceClaims stores replay-protection claims in Postgres.
type PostgresNonceClaims struct {
	db Querier
}

var _ NonceClaims = (*PostgresNonceClaims)(nil)
var _ Querier = (*pgxpool.Pool)(nil)

const (
	claimNonceSQL = `INSERT INTO gateway_nonce_claims (payer, nonce)
VALUES ($1, $2)
ON CONFLICT (payer, nonce) DO NOTHING`

	releaseNonceSQL = `DELETE FROM gateway_nonce_claims
WHERE payer = $1 AND nonce = $2`
)

// NewPostgresNonceClaims panics on a nil Querier (a wiring bug).
func NewPostgresNonceClaims(db Querier) *PostgresNonceClaims {
	if db == nil {
		panic("gateway.NewPostgresNonceClaims: nil Querier")
	}
	return &PostgresNonceClaims{db: db}
}

// Claim atomically inserts a payer/nonce pair. It returns false when another
// request already owns the pair.
func (s *PostgresNonceClaims) Claim(ctx context.Context, payer, nonce string) (bool, error) {
	tag, err := s.db.Exec(ctx, claimNonceSQL, strings.ToLower(payer), strings.ToLower(nonce))
	if err != nil {
		return false, fmt.Errorf("claim gateway nonce: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// Release removes the pair after the handler has established that the upstream
// did not return 2xx. It is safe to call when the claim is already absent.
func (s *PostgresNonceClaims) Release(ctx context.Context, payer, nonce string) error {
	if _, err := s.db.Exec(ctx, releaseNonceSQL, strings.ToLower(payer), strings.ToLower(nonce)); err != nil {
		return fmt.Errorf("release gateway nonce: %w", err)
	}
	return nil
}
