package report

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

type Postgres struct{ pool *pgxpool.Pool }

func NewPostgres(pool *pgxpool.Pool) *Postgres { return &Postgres{pool: pool} }

func (p *Postgres) Load(ctx context.Context, start, end time.Time) (Snapshot, error) {
	result := Snapshot{Wallets: make(map[common.Address]bool), PayTos: make(map[common.Address]bool)}
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT address FROM wallets")
		if err != nil {
			return err
		}
		result.Wallets, err = readAddresses(rows)
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, "SELECT DISTINCT pay_to FROM services WHERE network = $1 AND lower(asset) = lower($2)",
			x402.NetworkBaseSepolia, evm.BaseSepoliaUSDC)
		if err != nil {
			return err
		}
		result.PayTos, err = readAddresses(rows)
		if err != nil {
			return err
		}

		const query = `SELECT id::text, payer, pay_to, nonce, tx_hash, amount FROM payments
			WHERE state = 'SETTLED' AND settled_at >= $1 AND settled_at < $2
			  AND network = $3 AND lower(asset) = lower($4)
			ORDER BY settled_at, id`
		rows, err = tx.Query(ctx, query, start, end, x402.NetworkBaseSepolia, evm.BaseSepoliaUSDC)
		if err != nil {
			return err
		}
		result.Payments, err = pgx.CollectRows(rows, readPayment)
		if err != nil {
			return err
		}
		for _, payment := range result.Payments {
			result.Wallets[payment.Payer] = true
			result.PayTos[payment.PayTo] = true
		}
		return nil
	})
	return result, err
}

func readAddresses(rows pgx.Rows) (map[common.Address]bool, error) {
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	addresses := make(map[common.Address]bool, len(values))
	for _, value := range values {
		if !common.IsHexAddress(value) {
			return nil, errors.New("invalid stored wallet or recipient address")
		}
		addresses[common.HexToAddress(value)] = true
	}
	return addresses, nil
}

func readPayment(row pgx.CollectableRow) (SettledPayment, error) {
	var payment SettledPayment
	var payer, payTo string
	var nonce []byte
	var txHash *string
	var amount money.Amount
	if err := row.Scan(&payment.ID, &payer, &payTo, &nonce, &txHash, &amount); err != nil {
		return SettledPayment{}, err
	}
	if !common.IsHexAddress(payer) || !common.IsHexAddress(payTo) || len(nonce) != common.HashLength || amount <= 0 {
		return SettledPayment{}, fmt.Errorf("invalid settlement metadata on payment %s", payment.ID)
	}
	payment.Payer, payment.PayTo = common.HexToAddress(payer), common.HexToAddress(payTo)
	payment.Nonce, payment.Amount = common.Hash(nonce), amount
	if txHash != nil {
		if err := payment.TxHash.UnmarshalText([]byte(*txHash)); err != nil {
			return SettledPayment{}, fmt.Errorf("invalid settlement transaction hash on payment %s", payment.ID)
		}
	}
	return payment, nil
}

// Save writes the run and its differences atomically.
func (p *Postgres) Save(ctx context.Context, result Result) (string, error) {
	const insertRun = `INSERT INTO reconciliation_runs
		(kind, report_day, confirmed_block, from_block, until_block, totals, mismatches)
		VALUES ('daily_report', $1::text::date, $2, $3, $4, $5, $6) RETURNING id::text`
	const insertMismatch = `INSERT INTO reconciliation_results (run_id, payment_id, kind, details)
		VALUES ($1, NULLIF($2, '')::uuid, $3, $4)`
	var id string
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, insertRun, result.Day, result.ConfirmedBlock, result.FromBlock, result.UntilBlock,
			result.Totals, len(result.Mismatches)).Scan(&id); err != nil {
			return err
		}
		for _, mismatch := range result.Mismatches {
			if _, err := tx.Exec(ctx, insertMismatch, id, mismatch.PaymentID, mismatch.Kind, mismatch); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return id, nil
}
