package catalog

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// Repository reads the seeded catalog. It is read-only: the catalog changes only by migration (D-24).
type Repository interface {
	List(ctx context.Context) ([]Service, error)
	Get(ctx context.Context, id string) (Service, error)
}

// PostgresRepository reads services and their merchant from Postgres.
type PostgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository panics on a nil pool (a wiring bug).
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	if pool == nil {
		panic("catalog.NewPostgresRepository: nil pool")
	}
	return &PostgresRepository{pool: pool}
}

const selectServices = `
SELECT s.id::text, m.id::text, m.name, s.name, s.description, s.method, s.gateway_path,
       s.upstream_url, s.price, s.network, s.asset, s.pay_to, s.max_timeout_seconds
FROM services s JOIN merchants m ON m.id = s.merchant_id`

// List returns every service ordered by ID (the seeded IDs follow the D-24 order).
func (r *PostgresRepository) List(ctx context.Context) ([]Service, error) {
	rows, err := r.pool.Query(ctx, selectServices+" ORDER BY s.id")
	if err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	defer rows.Close()
	var out []Service
	for rows.Next() {
		s, err := scanService(rows)
		if err != nil {
			return nil, fmt.Errorf("list services: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	return out, nil
}

// Get returns one service, or ErrNotFound. A malformed ID is ErrNotFound without a query,
// so a bad path never becomes a Postgres cast error (and a 500).
func (r *PostgresRepository) Get(ctx context.Context, id string) (Service, error) {
	if !IsID(id) {
		return Service{}, ErrNotFound
	}
	s, err := scanService(r.pool.QueryRow(ctx, selectServices+" WHERE s.id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Service{}, ErrNotFound
	}
	if err != nil {
		return Service{}, fmt.Errorf("get service %s: %w", id, err)
	}
	return s, nil
}

// scanService reads one row and refuses a row that breaks the catalog rules.
func scanService(row pgx.Row) (Service, error) {
	var s Service
	var price int64
	if err := row.Scan(&s.ID, &s.Merchant.ID, &s.Merchant.Name, &s.Name, &s.Description, &s.Method,
		&s.GatewayPath, &s.UpstreamURL, &price, &s.Network, &s.Asset, &s.PayTo, &s.MaxTimeoutSeconds); err != nil {
		return Service{}, err
	}
	s.Price = money.Amount(price) // D-08: BIGINT atomic units, never a float
	if err := Validate(s); err != nil {
		return Service{}, err
	}
	return s, nil
}
