// Package budget moves per-agent budget counters and journal entries together (D-11, D-12).
package budget

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

var (
	// ErrBudgetNotFound indicates that the agent has no budget row to fund.
	ErrBudgetNotFound = errors.New("budget: agent budget not found")
	// ErrInsufficientBudget indicates that no budget row could cover a reservation.
	ErrInsufficientBudget = errors.New("budget: insufficient available funds")
	// ErrInsufficientReserved indicates that a settle or release exceeds the reserved balance.
	ErrInsufficientReserved = errors.New("budget: insufficient reserved funds")
)

// Repository updates counters and posts corresponding ledger entries in caller-owned transactions.
// For payment movements the caller owns payment locking and transitions,
// and supplies the payment's agent ID and amount.
type Repository struct {
	journal *ledger.Ledger
	clock   clock.Clock
}

// New builds a repository over the existing ledger and clock.
func New(journal *ledger.Ledger, clk clock.Clock) *Repository {
	if journal == nil || clk == nil {
		panic("budget.New: ledger and clock are required")
	}
	return &Repository{journal: journal, clock: clk}
}

// Fund increases the agent's total funded amount and posts a treasury transfer.
func (r *Repository) Fund(ctx context.Context, tx pgx.Tx, agentID string, amount money.Amount) error {
	entry, err := ledger.FundEntry(agentID, amount)
	if err != nil {
		return err
	}
	const query = `
UPDATE budgets
SET limit_amount = limit_amount + $2, updated_at = $3
WHERE agent_id = $1`
	return r.updateAndPost(ctx, tx, query, agentID, amount, entry, ErrBudgetNotFound)
}

// Reserve moves available funds to reserved for a payment. A guarded update arbitrates concurrent reservations.
func (r *Repository) Reserve(ctx context.Context, tx pgx.Tx, paymentID, agentID string, amount money.Amount) error {
	entry, err := ledger.ReserveEntry(paymentID, agentID, amount)
	if err != nil {
		return err
	}
	const query = `
UPDATE budgets
SET reserved = reserved + $2, updated_at = $3
WHERE agent_id = $1` + reserveGuard
	return r.updateAndPost(ctx, tx, query, agentID, amount, entry, ErrInsufficientBudget)
}

// Settle moves a payment's reserved funds to spent.
func (r *Repository) Settle(ctx context.Context, tx pgx.Tx, paymentID, agentID string, amount money.Amount) error {
	entry, err := ledger.SettleEntry(paymentID, agentID, amount)
	if err != nil {
		return err
	}
	const query = `
UPDATE budgets
SET reserved = reserved - $2, spent = spent + $2, updated_at = $3
WHERE agent_id = $1 AND reserved >= $2`
	return r.updateAndPost(ctx, tx, query, agentID, amount, entry, ErrInsufficientReserved)
}

// Release returns a payment's reserved funds to available.
func (r *Repository) Release(ctx context.Context, tx pgx.Tx, paymentID, agentID string, amount money.Amount) error {
	entry, err := ledger.ReleaseEntry(paymentID, agentID, amount)
	if err != nil {
		return err
	}
	const query = `
UPDATE budgets
SET reserved = reserved - $2, updated_at = $3
WHERE agent_id = $1 AND reserved >= $2`
	return r.updateAndPost(ctx, tx, query, agentID, amount, entry, ErrInsufficientReserved)
}

func (r *Repository) updateAndPost(
	ctx context.Context, tx pgx.Tx, query, agentID string, amount money.Amount, entry ledger.Entry, noRows error,
) error {
	// pgx implements nested transactions with savepoints. A failed post rolls back
	// this counter change even if the caller handles the error and commits other work.
	err := pgx.BeginFunc(ctx, tx, func(movementTx pgx.Tx) error {
		tag, err := movementTx.Exec(ctx, query, agentID, int64(amount), r.clock.Now())
		if err != nil {
			return fmt.Errorf("update counters: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return noRows
		}
		_, err = r.journal.Post(ctx, movementTx, entry)
		return err
	})
	if err != nil {
		return fmt.Errorf("budget %s: %w", entry.Kind, err)
	}
	return nil
}
