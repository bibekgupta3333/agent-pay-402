package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

const recentPaymentLimit = 20

// Detail contains the agent and the financial data shown on its operator page.
type Detail struct {
	Agent          Agent
	Budget         policyapi.BudgetCounters
	Policy         policy.Policy
	RecentPayments []store.PaymentSummary
}

// GetDetail reads the admin agent projection from one database snapshot.
func (s *Service) GetDetail(ctx context.Context, id string) (Detail, error) {
	return s.repo.getDetail(ctx, id, s.clock.Now())
}

func (r *PostgresRepository) getDetail(ctx context.Context, id string, at time.Time) (Detail, error) {
	if !ids.Valid(id) {
		return Detail{}, ErrNotFound
	}

	var detail Detail
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, r.pool, options, func(tx pgx.Tx) error {
		a, err := r.get(ctx, tx, id)
		if err != nil {
			return err
		}
		financial, err := policyapi.ReadContext(ctx, tx, id, at)
		if err != nil {
			return fmt.Errorf("get agent budget and policy: %w", err)
		}
		const query = `SELECT ` + store.PaymentSummaryColumns + ` FROM payments
			WHERE agent_id = $1
			ORDER BY created_at DESC, id DESC
			LIMIT $2`
		rows, err := tx.Query(ctx, query, id, recentPaymentLimit)
		if err != nil {
			return fmt.Errorf("query recent agent payments: %w", err)
		}
		payments, err := pgx.CollectRows(rows, pgx.RowToStructByPos[store.PaymentSummary])
		if err != nil {
			return fmt.Errorf("read recent agent payments: %w", err)
		}
		for i := range payments {
			payments[i].CreatedAt = payments[i].CreatedAt.UTC()
		}
		detail = Detail{Agent: a, Budget: financial.Budget, Policy: financial.Rules, RecentPayments: payments}
		return nil
	})
	if err != nil {
		return Detail{}, err
	}
	return detail, nil
}
