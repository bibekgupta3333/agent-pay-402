package demo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/audit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

// PostgresBackend uses the normal agent, budget and policy repositories.
type PostgresBackend struct {
	db     *store.Store
	budget *budget.Repository
	agents agent.ServiceDeps
}

// NewPostgresBackend uses the same agent dependencies as the normal registration
// service, with its transaction runner supplied by the demo reset.
func NewPostgresBackend(db *store.Store, budgets *budget.Repository, agents agent.ServiceDeps) (*PostgresBackend, error) {
	if db == nil || budgets == nil {
		return nil, errors.New("demo: store and budget repository are required")
	}
	agents.Tx = db
	if _, err := agent.NewService(agents); err != nil {
		return nil, err
	}
	return &PostgresBackend{db: db, budget: budgets, agents: agents}, nil
}

type joinedTx struct{ pgx.Tx }

func (j joinedTx) WithTx(_ context.Context, fn func(pgx.Tx) error) error {
	return fn(j.Tx)
}

// Reset commits registration, initial policy, treasury funding and pausing the
// exact previous demo agent in one transaction.
func (p *PostgresBackend) Reset(ctx context.Context, name, previousID string, amount money.Amount) (agent.Created, error) {
	var created agent.Created
	err := p.db.WithTx(ctx, func(tx pgx.Tx) error {
		deps := p.agents
		deps.Tx = joinedTx{tx}
		agents, err := agent.NewService(deps)
		if err != nil {
			return err
		}
		created, err = agents.Create(ctx, name)
		if err != nil {
			return err
		}
		now := deps.Clock.Now()
		cap, daily := perPurchaseMax, dailyLimit
		if _, err := policyapi.Replace(ctx, tx, created.Agent.ID, policy.Policy{PerPurchaseMax: &cap, DailyLimit: &daily}, now); err != nil {
			return err
		}
		if err := p.budget.Fund(ctx, tx, created.Agent.ID, amount); err != nil {
			return err
		}
		if previousID != "" {
			_, err := tx.Exec(ctx, `
UPDATE agents SET status = 'paused', version = version + 1, updated_at = $2
WHERE id = $1 AND status <> 'paused'`, previousID, now)
			return err
		}
		return nil
	})
	if err != nil {
		return agent.Created{}, err
	}
	return created, nil
}

// Observe collects this demo agent's persisted outcomes and the standard audit results.
func (p *PostgresBackend) Observe(ctx context.Context, agentID string) (Observation, error) {
	var result Observation
	db := p.db.Pool()
	err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		current, err := policyapi.ReadContext(ctx, tx, agentID, p.agents.Clock.Now())
		if err != nil {
			return err
		}
		result.Budget = Budget{
			Limit: current.Budget.Limit, Spent: current.Budget.Spent,
			Reserved: current.Budget.Reserved, Available: current.Budget.Available,
		}
		const query = `
SELECT p.service_id::text, p.state, COALESCE(p.denial_reason,''), p.amount,
       COUNT(j.id), COUNT(j.id) FILTER (WHERE j.kind = 'settle')
FROM payments p LEFT JOIN journal_entries j ON j.payment_id = p.id
WHERE p.agent_id = $1 GROUP BY p.id`
		rows, err := tx.Query(ctx, query, agentID)
		if err != nil {
			return err
		}
		result.Payments, err = pgx.CollectRows(rows, pgx.RowToStructByPos[PaymentObservation])
		return err
	})
	if err != nil {
		return Observation{}, err
	}
	findings, err := audit.Check(ctx, db)
	if err != nil {
		return Observation{}, err
	}
	result.Audit = make(map[string]int)
	for _, finding := range findings {
		result.Audit[finding.Invariant]++
	}
	return result, nil
}

// SettlementEvidence reads the worker's result and reconstructs the reserved
// balance at the recorded UNKNOWN event, even if the worker already settled it.
func (p *PostgresBackend) SettlementEvidence(ctx context.Context, agentID, paymentID string) (SettlementEvidence, error) {
	const query = `
SELECT pay.state, COALESCE(pay.tx_hash, ''),
       EXISTS (SELECT 1 FROM payment_events WHERE payment_id = pay.id AND from_state = 'UNKNOWN'
               AND to_state = 'SETTLED' AND event = 'chain_used'),
       COALESCE((
         SELECT SUM(post.amount)
         FROM journal_entries j JOIN postings post ON post.entry_id = j.id
         JOIN accounts a ON a.id = post.account_id
         WHERE j.payment_id = pay.id AND a.agent_id = pay.agent_id AND a.kind = 'agent_reserved'
           AND j.created_at <= (SELECT created_at FROM payment_events WHERE payment_id = pay.id
                                AND to_state = 'UNKNOWN' ORDER BY id LIMIT 1)
       ), 0)::bigint
FROM payments pay WHERE pay.id = $1 AND pay.agent_id = $2`
	var result SettlementEvidence
	err := p.db.Pool().QueryRow(ctx, query, paymentID, agentID).Scan(&result.State, &result.TxHash, &result.ByReconcile, &result.Held)
	return result, err
}
