package purchase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// PostgresRepository stores purchase submissions and their idempotency claims in one row.
type PostgresRepository struct{ pool *pgxpool.Pool }

// NewPostgresRepository panics when pool is nil (a wiring error).
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	if pool == nil {
		panic("purchase.NewPostgresRepository: nil pool")
	}
	return &PostgresRepository{pool: pool}
}

const purchaseColumns = `id::text, agent_id::text, service_id::text, state, amount, network,
asset, pay_to, payer, tx_hash, created_at, settled_at, response`

// FindByKey checks an existing idempotency claim before caller-side catalog or price checks.
func (r *PostgresRepository) FindByKey(ctx context.Context, agentID, key string) (Payment, *UpstreamResponse, [32]byte, bool, error) {
	const query = `SELECT ` + purchaseColumns + `, request_hash FROM purchase_requests
WHERE agent_id = $1 AND idempotency_key = $2`
	p, response, hashBytes, err := scanExisting(r.pool.QueryRow(ctx, query, agentID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, nil, [32]byte{}, false, nil
	}
	if err != nil {
		return Payment{}, nil, [32]byte{}, false, fmt.Errorf("find purchase idempotency key: %w", err)
	}
	if len(hashBytes) != sha256.Size {
		return Payment{}, nil, [32]byte{}, false, errors.New("stored purchase request hash has invalid length")
	}
	var hash [32]byte
	copy(hash[:], hashBytes)
	return p, response, hash, true, nil
}

// Create atomically reserves the per-agent key with the initial pending record. PostgreSQL's
// unique constraint serializes concurrent claims; only the winner may call the processor.
func (r *PostgresRepository) Create(ctx context.Context, p Payment, key string, requestHash [32]byte, request json.RawMessage) (Payment, *UpstreamResponse, bool, error) {
	const insert = `INSERT INTO purchase_requests
(id, agent_id, service_id, idempotency_key, request_hash, request, state, response,
 amount, network, asset, pay_to, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, 'PENDING', NULL, $7, $8, $9, $10, $11, $11)
ON CONFLICT (agent_id, idempotency_key) DO NOTHING
RETURNING ` + purchaseColumns
	created, response, err := scanPurchase(r.pool.QueryRow(ctx, insert, p.ID, p.AgentID, p.ServiceID, key,
		requestHash[:], []byte(request), p.Amount, p.Network, p.Asset, p.PayTo, p.CreatedAt))
	if err == nil {
		return created, response, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return Payment{}, nil, false, ErrNotFound
		}
		return Payment{}, nil, false, fmt.Errorf("create purchase: %w", err)
	}

	const existing = `SELECT ` + purchaseColumns + `, request_hash FROM purchase_requests
WHERE agent_id = $1 AND idempotency_key = $2`
	existingPayment, existingResponse, existingHash, err := scanExisting(r.pool.QueryRow(ctx, existing, p.AgentID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, nil, false, fmt.Errorf("load idempotency claim: %w", err)
	}
	if err != nil {
		return Payment{}, nil, false, fmt.Errorf("load idempotency claim: %w", err)
	}
	if !bytes.Equal(existingHash, requestHash[:]) {
		return Payment{}, nil, false, ErrIdempotencyConflict
	}
	return existingPayment, existingResponse, true, nil
}

// Complete records a processor-confirmed settlement. A failed update is never interpreted as
// a failed payment; the caller returns an error and does not retry the processor.
func (r *PostgresRepository) Complete(ctx context.Context, agentID, id string, state State, response *UpstreamResponse, payer, txHash *string, settledAt *time.Time) (Payment, error) {
	if state != StateSettled || settledAt == nil {
		return Payment{}, errors.New("complete purchase: only a confirmed settlement can complete a purchase")
	}
	encoded, err := marshalResponse(response)
	if err != nil {
		return Payment{}, err
	}
	const query = `UPDATE purchase_requests SET state = $3, response = $4, payer = $5,
tx_hash = $6, settled_at = $7, updated_at = $7
WHERE agent_id = $1 AND id = $2 AND state = 'PENDING' RETURNING ` + purchaseColumns
	p, _, err := scanPurchase(r.pool.QueryRow(ctx, query, agentID, id, state, encoded, payer, txHash, settledAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, ErrNotFound
	}
	if err != nil {
		return Payment{}, fmt.Errorf("complete purchase: %w", err)
	}
	return p, nil
}

// MarkUnknown persists that processing returned without proof of settlement. While the
// processor runs, PENDING means in-flight; after this transition retries return 202 UNKNOWN.
func (r *PostgresRepository) MarkUnknown(ctx context.Context, agentID, id string, payer, txHash *string, updatedAt time.Time) (Payment, error) {
	const query = `UPDATE purchase_requests SET state = 'UNKNOWN', payer = COALESCE($3, payer),
tx_hash = COALESCE($4, tx_hash), updated_at = $5
WHERE agent_id = $1 AND id = $2 AND state = 'PENDING' RETURNING ` + purchaseColumns
	p, _, err := scanPurchase(r.pool.QueryRow(ctx, query, agentID, id, payer, txHash, updatedAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, ErrNotFound
	}
	if err != nil {
		return Payment{}, fmt.Errorf("mark purchase unknown: %w", err)
	}
	return p, nil
}

// Abort removes a claimed request only when processing proved no signed payment was submitted.
func (r *PostgresRepository) Abort(ctx context.Context, agentID, id string) error {
	const query = `DELETE FROM purchase_requests WHERE agent_id = $1 AND id = $2 AND state = 'PENDING'`
	tag, err := r.pool.Exec(ctx, query, agentID, id)
	if err != nil {
		return fmt.Errorf("abort unsubmitted purchase: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// Get finds one purchase belonging to the requesting agent.
func (r *PostgresRepository) Get(ctx context.Context, agentID, id string) (Payment, *UpstreamResponse, error) {
	const query = `SELECT ` + purchaseColumns + ` FROM purchase_requests WHERE agent_id = $1 AND id = $2`
	p, response, err := scanPurchase(r.pool.QueryRow(ctx, query, agentID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, nil, ErrNotFound
	}
	if err != nil {
		return Payment{}, nil, fmt.Errorf("get purchase: %w", err)
	}
	return p, response, nil
}

func scanPurchase(row pgx.Row) (Payment, *UpstreamResponse, error) {
	var p Payment
	var amount int64
	var payer, txHash pgtype.Text
	var settledAt pgtype.Timestamptz
	var raw []byte
	if err := row.Scan(&p.ID, &p.AgentID, &p.ServiceID, &p.State, &amount, &p.Network, &p.Asset, &p.PayTo,
		&payer, &txHash, &p.CreatedAt, &settledAt, &raw); err != nil {
		return Payment{}, nil, err
	}
	p.Amount = money.Amount(amount)
	if payer.Valid {
		p.Payer = &payer.String
	}
	if txHash.Valid {
		p.TxHash = &txHash.String
	}
	if settledAt.Valid {
		p.SettledAt = &settledAt.Time
	}
	response, err := unmarshalResponse(raw)
	return p, response, err
}

func scanExisting(row pgx.Row) (Payment, *UpstreamResponse, []byte, error) {
	var p Payment
	var amount int64
	var payer, txHash pgtype.Text
	var settledAt pgtype.Timestamptz
	var raw, hash []byte
	if err := row.Scan(&p.ID, &p.AgentID, &p.ServiceID, &p.State, &amount, &p.Network, &p.Asset, &p.PayTo,
		&payer, &txHash, &p.CreatedAt, &settledAt, &raw, &hash); err != nil {
		return Payment{}, nil, nil, err
	}
	p.Amount = money.Amount(amount)
	if payer.Valid {
		p.Payer = &payer.String
	}
	if txHash.Valid {
		p.TxHash = &txHash.String
	}
	if settledAt.Valid {
		p.SettledAt = &settledAt.Time
	}
	response, err := unmarshalResponse(raw)
	return p, response, hash, err
}

func marshalResponse(response *UpstreamResponse) ([]byte, error) {
	if response == nil {
		return nil, nil
	}
	b, err := json.Marshal(response)
	if err != nil {
		return nil, fmt.Errorf("marshal purchase response: %w", err)
	}
	return b, nil
}

func unmarshalResponse(raw []byte) (*UpstreamResponse, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var response UpstreamResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("decode purchase response: %w", err)
	}
	return &response, nil
}
