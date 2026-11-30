// Package policyapi persists spending policies and exposes the admin policy endpoints.
package policyapi

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
)

// Querier is implemented by a PostgreSQL pool and by a caller-owned transaction.
type Querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Record is the stored policy and its revision.
type Record struct {
	Rules     policy.Policy
	Version   int
	UpdatedAt time.Time
}

// Read retrieves the current policy for one agent.
func Read(ctx context.Context, q Querier, agentID string) (Record, error) {
	const query = `SELECT rules, version, updated_at FROM policies WHERE agent_id = $1`
	var record Record
	err := q.QueryRow(ctx, query, agentID).Scan(&record.Rules, &record.Version, &record.UpdatedAt)
	return record, err
}

// Replace validates and replaces all rules, incrementing the revision in the same statement.
func Replace(ctx context.Context, q Querier, agentID string, rules policy.Policy, at time.Time) (Record, error) {
	if err := rules.Validate(); err != nil {
		return Record{}, err
	}
	const query = `
UPDATE policies
SET rules = $2, version = version + 1, updated_at = $3
WHERE agent_id = $1
RETURNING version, updated_at`
	record := Record{Rules: rules}
	err := q.QueryRow(ctx, query, agentID, rules, at).Scan(&record.Version, &record.UpdatedAt)
	return record, err
}

// BudgetCounters are the agent's lifetime counters.
type BudgetCounters struct {
	Limit     money.Amount
	Reserved  money.Amount
	Spent     money.Amount
	Available money.Amount
}

// AgentContext is the current policy, status and budget in one database snapshot.
// Usage is loaded when the policy has a daily cap.
type AgentContext struct {
	Rules       policy.Policy
	Status      string
	Budget      BudgetCounters
	Usage       policy.Usage
	DayResetsAt time.Time
}

// ReadContext reads the agent's state and usage in the UTC day containing at.
// Usage counts outstanding reservations and settled payments by payment creation date.
func ReadContext(ctx context.Context, q Querier, agentID string, at time.Time) (AgentContext, error) {
	start := policy.UTCDayStart(at)
	next := start.AddDate(0, 0, 1)
	const query = `
SELECT p.rules, a.status, b.limit_amount, b.reserved, b.spent, b.limit_amount - b.reserved - b.spent,
       CASE WHEN p.rules->>'daily_limit' IS NOT NULL THEN (
           SELECT COALESCE(SUM(pay.amount), 0)::bigint
           FROM payments pay
           WHERE pay.agent_id = a.id AND pay.created_at >= $2 AND pay.created_at < $3
             AND pay.state IN ('RESERVED', 'SIGNED', 'SUBMITTED', 'UNKNOWN', 'SETTLED')
       ) ELSE 0 END
FROM agents a
JOIN policies p ON p.agent_id = a.id
JOIN budgets b ON b.agent_id = a.id
WHERE a.id = $1`
	result := AgentContext{DayResetsAt: next}
	err := q.QueryRow(ctx, query, agentID, start, next).Scan(
		&result.Rules, &result.Status, &result.Budget.Limit, &result.Budget.Reserved,
		&result.Budget.Spent, &result.Budget.Available, &result.Usage.Today,
	)
	return result, err
}

// Evaluate applies the stored policy inside tx before the caller reserves this purchase.
// It leaves payment state and ledger writes to the caller. The daily cap is soft under concurrency.
func Evaluate(ctx context.Context, tx pgx.Tx, agentID string, amount money.Amount, at time.Time) (policy.Decision, error) {
	current, err := ReadContext(ctx, tx, agentID, at)
	if err != nil {
		return policy.Decision{}, err
	}
	return policy.Evaluate(current.Rules, policy.Request{AgentStatus: current.Status, Amount: amount}, current.Usage), nil
}
