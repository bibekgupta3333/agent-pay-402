package policy

import (
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// Reason is the stable reason code for a policy denial. An empty reason permits the purchase.
type Reason string

const (
	ReasonAgentPaused    Reason = "agent_paused"
	ReasonPerPurchaseMax Reason = "per_tx_max"
	ReasonDailyLimit     Reason = "daily_limit"
)

// Request carries the agent's persisted status and the validated purchase amount.
type Request struct {
	AgentStatus string
	Amount      money.Amount
}

// Usage is the usage snapshot for the request's UTC day.
type Usage struct {
	Today money.Amount // Sum of spent and reserved amounts for the UTC day.
}

// Decision reports whether a purchase is allowed and carries the first denial reason, if any.
type Decision struct {
	Allowed bool
	Reason  Reason
}

// Evaluate checks a validated policy in order: agent status, per-purchase max, then daily limit.
func Evaluate(policy Policy, request Request, usage Usage) Decision {
	if reason := RuleStatus(request.AgentStatus); reason != "" {
		return Decision{Reason: reason}
	}
	if reason := RulePerPurchaseMax(policy.PerPurchaseMax, request.Amount); reason != "" {
		return Decision{Reason: reason}
	}
	if reason := RuleDailyLimit(policy.DailyLimit, request.Amount, usage); reason != "" {
		return Decision{Reason: reason}
	}
	return Decision{Allowed: true}
}

// RuleStatus permits only active agents.
func RuleStatus(status string) Reason {
	if status != "active" {
		return ReasonAgentPaused
	}
	return ""
}

// RulePerPurchaseMax denies amounts greater than a configured limit.
func RulePerPurchaseMax(limit *money.Amount, amount money.Amount) Reason {
	if limit != nil && amount > *limit {
		return ReasonPerPurchaseMax
	}
	return ""
}

// RuleDailyLimit denies when daily usage plus this purchase exceeds a configured limit.
// The snapshot is read before reservation, so the limit is soft under concurrency.
func RuleDailyLimit(limit *money.Amount, amount money.Amount, usage Usage) Reason {
	if limit == nil {
		return ""
	}
	total, err := money.Add(usage.Today, amount)
	if err != nil || total > *limit {
		return ReasonDailyLimit
	}
	return ""
}

// UTCDayStart returns midnight UTC for the instant used to select the daily usage snapshot.
func UTCDayStart(at time.Time) time.Time {
	year, month, day := at.UTC().Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
