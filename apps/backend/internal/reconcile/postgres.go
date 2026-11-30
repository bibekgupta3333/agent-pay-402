package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

var errInvalidResult = errors.New("invalid reconciliation result")

const reconcilablePayment = `state = 'UNKNOWN' AND network = $1 AND lower(asset) = $2`

// PostgresRepository persists reconciliation results using the M2 payment store.
type PostgresRepository struct {
	db      *store.Store
	budgets *budget.Repository
}

var _ Repository = (*PostgresRepository)(nil)

// NewPostgresRepository uses the application pool and budget repository.
func NewPostgresRepository(pool *pgxpool.Pool, budgets *budget.Repository) *PostgresRepository {
	return &PostgresRepository{db: store.New(pool), budgets: budgets}
}

// LoadDue reads due Base Sepolia USDC payments in a stable order. The read takes
// no locks across RPC calls. Apply fences writes with the loaded row version.
func (r *PostgresRepository) LoadDue(ctx context.Context, now time.Time, limit int) ([]UnknownPayment, error) {
	const query = `
		SELECT id, version, payer, nonce, valid_before, COALESCE(tx_hash, ''), submitted_block_hint
		FROM payments
		WHERE ` + reconcilablePayment + `
		  AND (recon_next_check_at IS NULL OR recon_next_check_at <= $3)
		ORDER BY recon_next_check_at NULLS FIRST, updated_at, id
		LIMIT $4`
	rows, err := r.db.Pool().Query(ctx, query, x402.NetworkBaseSepolia, strings.ToLower(evm.BaseSepoliaUSDC), now, limit)
	if err != nil {
		return nil, fmt.Errorf("query due reconciliation payments: %w", err)
	}
	payments, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (UnknownPayment, error) {
		var p UnknownPayment
		var payer string
		var nonce []byte
		var hint *int64
		if err := row.Scan(&p.ID, &p.Version, &payer, &nonce, &p.ValidBefore, &p.StoredTxHash, &hint); err != nil {
			return UnknownPayment{}, err
		}
		// A malformed payer yields an inconclusive attempt without a chain read.
		if common.IsHexAddress(payer) {
			p.Payer = common.HexToAddress(payer)
		}
		copy(p.Nonce[:], nonce) // The payments constraints require a 32-byte nonce for UNKNOWN.
		if hint != nil && *hint >= 0 {
			block := uint64(*hint)
			p.LogFromBlock = &block
		}
		return p, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read due reconciliation payments: %w", err)
	}
	return payments, nil
}

// Apply records one attempt only if the payment is still UNKNOWN at the loaded
// version. Terminal attempts commit the journal, budget, history, and replay together.
func (r *PostgresRepository) Apply(ctx context.Context, id string, version int64, result Result) error {
	if version < 1 || version > math.MaxInt32 || !validResult(result) {
		return fmt.Errorf("payment %s: %w", id, errInvalidResult)
	}
	terminal := result.Event != ""
	var nextCheck *time.Time
	if !terminal {
		nextCheck = &result.NextCheckAt
	}
	var readError *string
	if result.ReadError != nil {
		message := result.ReadError.Error()
		readError = &message
	}

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// An inconclusive attempt still advances the version, so two workers
		// checking the same row cannot both overwrite its retry schedule.
		// CompletePurchasePayment advances the version itself for terminal attempts.
		const update = `
			UPDATE payments
			SET recon_attempts = recon_attempts + 1, recon_last_checked_at = $5,
			    recon_auth_state = $6, recon_last_error = $7, recon_next_check_at = $8,
			    version = version + CASE WHEN $9::boolean THEN 0 ELSE 1 END
			WHERE ` + reconcilablePayment + ` AND id = $3 AND version = $4
			RETURNING CASE WHEN $9 THEN upstream_response END`
		var upstream json.RawMessage
		err := tx.QueryRow(ctx, update, x402.NetworkBaseSepolia, strings.ToLower(evm.BaseSepoliaUSDC), id,
			int(version), result.CheckedAt, result.AuthState, readError, nextCheck, terminal).Scan(&upstream)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("record reconciliation attempt for %s: %w", id, err)
		}
		if !terminal {
			return nil
		}

		completion := store.PurchasePaymentCompletion{
			Event: result.Event, Reason: string(result.Event), UpstreamResponse: upstream,
		}
		if result.Event == payment.EventChainUsed {
			completion.TxHash = result.TxHash.Hex()
		}
		if err := store.CompletePurchasePayment(ctx, tx, r.budgets, id, payment.StateUnknown, int(version), completion); err != nil {
			return err
		}
		row, err := store.GetPurchasePayment(ctx, tx, id)
		if err != nil {
			return err
		}
		reply, err := purchase.TerminalReplay(row)
		if err != nil {
			return fmt.Errorf("encode reconciliation reply for %s: %w", id, err)
		}
		return idempotency.CompleteReconciledPayment(ctx, tx, id, result.CheckedAt, reply)
	})
}

func validResult(result Result) bool {
	if result.CheckedAt.IsZero() {
		return false
	}
	hasHash := result.TxHash != (common.Hash{})
	if result.Event == "" {
		return !hasHash && result.NextCheckAt.After(result.CheckedAt)
	}
	if !result.NextCheckAt.IsZero() || result.ReadError != nil || result.AuthState == nil {
		return false
	}
	switch result.Event {
	case payment.EventChainUsed:
		return *result.AuthState && hasHash
	case payment.EventChainExpiredUnused:
		return !*result.AuthState && !hasHash
	default:
		return false
	}
}
