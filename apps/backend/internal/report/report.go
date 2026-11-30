// Package report compares the sandbox buyer's settled payments with confirmed USDC transfers.
package report

import (
	"cmp"
	"context"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

type SettledPayment struct {
	ID     string
	Payer  common.Address
	PayTo  common.Address
	Nonce  common.Hash
	TxHash common.Hash
	Amount money.Amount
}

type Snapshot struct {
	Payments []SettledPayment
	Wallets  map[common.Address]bool
	PayTos   map[common.Address]bool
}

type Repository interface {
	Load(context.Context, time.Time, time.Time) (Snapshot, error)
	Save(context.Context, Result) (string, error)
}

// Totals uses decimal strings for exact USDC atomic units. Delta is chain minus ledger.
type Totals struct {
	PayTo          string `json:"pay_to"`
	LedgerPayments int    `json:"ledger_payments"`
	ChainTransfers int    `json:"chain_transfers"`
	LedgerAmount   string `json:"ledger_amount"`
	ChainAmount    string `json:"chain_amount"`
	Delta          string `json:"delta"`
}

type Mismatch struct {
	Kind         string `json:"kind"`
	PaymentID    string `json:"payment_id,omitempty"`
	Payer        string `json:"payer"`
	PayTo        string `json:"pay_to"`
	ChainPayTo   string `json:"chain_pay_to,omitempty"`
	Nonce        string `json:"nonce,omitempty"`
	LedgerTxHash string `json:"ledger_tx_hash,omitempty"`
	ChainTxHash  string `json:"chain_tx_hash,omitempty"`
	LedgerAmount string `json:"ledger_amount"`
	ChainAmount  string `json:"chain_amount"`
}

type Result struct {
	ID             string     `json:"id,omitempty"`
	Day            string     `json:"day"`
	ConfirmedBlock uint64     `json:"confirmed_block"`
	FromBlock      uint64     `json:"from_block"`
	UntilBlock     uint64     `json:"until_block_exclusive"`
	Totals         []Totals   `json:"totals"`
	Mismatches     []Mismatch `json:"mismatches"`
}

// Run compares one UTC day of database settled_at timestamps to the same UTC
// day of confirmed block timestamps. It saves only complete reports.
func Run(ctx context.Context, repo Repository, chain *Chain, day time.Time) (Result, error) {
	year, month, date := day.UTC().Date()
	start := time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	head, blocks, err := chain.dayRange(ctx, start, end)
	if err != nil {
		return Result{}, fmt.Errorf("determine confirmed day: %w", err)
	}
	snapshot, err := repo.Load(ctx, start, end)
	if err != nil {
		return Result{}, fmt.Errorf("load settled payments: %w", err)
	}
	transfers, err := chain.transfers(ctx, blocks, snapshot)
	if err != nil {
		return Result{}, fmt.Errorf("load confirmed transfers: %w", err)
	}
	result, err := compare(snapshot, transfers)
	if err != nil {
		return Result{}, err
	}
	result.Day, result.ConfirmedBlock = start.Format(time.DateOnly), head.Number
	result.FromBlock, result.UntilBlock = blocks.From, blocks.Until
	result.ID, err = repo.Save(ctx, result)
	if err != nil {
		return Result{}, fmt.Errorf("store daily report: %w", err)
	}
	return result, nil
}

type authorization struct {
	payer common.Address
	nonce common.Hash
}

func compare(snapshot Snapshot, transfers []chainTransfer) (Result, error) {
	type tally struct {
		ledger, chain       big.Int
		payments, transfers int
	}
	totals := make(map[common.Address]*tally)
	totalFor := func(payTo common.Address) *tally {
		if totals[payTo] == nil {
			totals[payTo] = new(tally)
		}
		return totals[payTo]
	}
	for payTo := range snapshot.PayTos {
		totalFor(payTo)
	}

	matches := make(map[authorization]chainTransfer)
	for _, transfer := range transfers {
		total := totalFor(transfer.payTo)
		total.chain.Add(&total.chain, transfer.amount)
		total.transfers++
		if transfer.nonce != nil {
			key := authorization{transfer.tx.payer, *transfer.nonce}
			if _, exists := matches[key]; exists {
				return Result{}, fmt.Errorf("duplicate confirmed authorization for payer %s and nonce %s", key.payer, key.nonce)
			}
			matches[key] = transfer
		}
	}

	result := Result{Totals: []Totals{}, Mismatches: []Mismatch{}}
	for _, payment := range snapshot.Payments {
		total := totalFor(payment.PayTo)
		amount := big.NewInt(int64(payment.Amount))
		total.ledger.Add(&total.ledger, amount)
		total.payments++
		mismatch := Mismatch{
			PaymentID: payment.ID, Payer: payment.Payer.Hex(), PayTo: payment.PayTo.Hex(),
			Nonce: payment.Nonce.Hex(), LedgerAmount: amount.String(), ChainAmount: "0",
		}
		if payment.TxHash != (common.Hash{}) {
			mismatch.LedgerTxHash = payment.TxHash.Hex()
		}
		key := authorization{payment.Payer, payment.Nonce}
		transfer, exists := matches[key]
		if !exists {
			mismatch.Kind = "mismatch_missing_onchain"
			result.Mismatches = append(result.Mismatches, mismatch)
			continue
		}
		delete(matches, key)
		mismatch.ChainPayTo = transfer.payTo.Hex()
		mismatch.ChainTxHash = transfer.tx.hash.Hex()
		mismatch.ChainAmount = transfer.amount.String()
		if transfer.payTo != payment.PayTo {
			mismatch.Kind = "mismatch_pay_to"
			result.Mismatches = append(result.Mismatches, mismatch)
		}
		if transfer.tx.hash != payment.TxHash {
			mismatch.Kind = "mismatch_tx_hash"
			result.Mismatches = append(result.Mismatches, mismatch)
		}
		if transfer.amount.Cmp(amount) != 0 {
			mismatch.Kind = "mismatch_amount"
			result.Mismatches = append(result.Mismatches, mismatch)
		}
	}
	for _, transfer := range transfers {
		mismatch := Mismatch{
			Kind: "mismatch_missing_ledger", Payer: transfer.tx.payer.Hex(), PayTo: transfer.payTo.Hex(),
			ChainTxHash: transfer.tx.hash.Hex(), LedgerAmount: "0", ChainAmount: transfer.amount.String(),
		}
		if transfer.nonce != nil {
			if _, unmatched := matches[authorization{transfer.tx.payer, *transfer.nonce}]; !unmatched {
				continue
			}
			mismatch.Nonce = transfer.nonce.Hex()
		}
		result.Mismatches = append(result.Mismatches, mismatch)
	}
	for payTo, total := range totals {
		result.Totals = append(result.Totals, Totals{
			PayTo: payTo.Hex(), LedgerPayments: total.payments, ChainTransfers: total.transfers,
			LedgerAmount: total.ledger.String(), ChainAmount: total.chain.String(),
			Delta: new(big.Int).Sub(&total.chain, &total.ledger).String(),
		})
	}
	slices.SortFunc(result.Totals, func(a, b Totals) int { return cmp.Compare(a.PayTo, b.PayTo) })
	slices.SortFunc(result.Mismatches, func(a, b Mismatch) int {
		return cmp.Or(cmp.Compare(a.PayTo, b.PayTo), cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.PaymentID, b.PaymentID), cmp.Compare(a.ChainTxHash, b.ChainTxHash),
			cmp.Compare(a.Payer, b.Payer), cmp.Compare(a.ChainAmount, b.ChainAmount))
	})
	return result, nil
}
