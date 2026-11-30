package policy_test

import (
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
)

func TestRuleStatus(t *testing.T) {
	for _, tt := range []struct {
		status string
		want   policy.Reason
	}{
		{"active", ""},
		{"paused", "agent_paused"},
		{"", "agent_paused"},
		{"unknown", "agent_paused"},
	} {
		if got := policy.RuleStatus(tt.status); got != tt.want {
			t.Errorf("RuleStatus(%q) = %q, want %q", tt.status, got, tt.want)
		}
	}
}

func TestRulePerPurchaseMax(t *testing.T) {
	limit, zero := money.USDC, money.Zero
	for _, tt := range []struct {
		name   string
		limit  *money.Amount
		amount money.Amount
		want   policy.Reason
	}{
		{"omitted", nil, money.Max, ""},
		{"below", &limit, limit - money.Unit, ""},
		{"equal", &limit, limit, ""},
		{"above", &limit, limit + money.Unit, "per_tx_max"},
		{"zero cap", &zero, money.Unit, "per_tx_max"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := policy.RulePerPurchaseMax(tt.limit, tt.amount); got != tt.want {
				t.Fatalf("reason = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRuleDailyLimit(t *testing.T) {
	limit, zero := money.USDC, money.Zero
	usage := policy.Usage{Today: 800000}
	remaining := limit - usage.Today
	for _, tt := range []struct {
		name   string
		limit  *money.Amount
		amount money.Amount
		usage  policy.Usage
		want   policy.Reason
	}{
		{"omitted", nil, money.Unit, policy.Usage{Today: money.Max}, ""},
		{"below", &limit, remaining - money.Unit, usage, ""},
		{"equal", &limit, remaining, usage, ""},
		{"above", &limit, remaining + money.Unit, usage, "daily_limit"},
		{"already over", &limit, money.Unit, policy.Usage{Today: limit + money.Unit}, "daily_limit"},
		{"zero cap", &zero, money.Unit, policy.Usage{}, "daily_limit"},
		{"overflow", &limit, money.Unit, policy.Usage{Today: money.Max}, "daily_limit"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := policy.RuleDailyLimit(tt.limit, tt.amount, tt.usage); got != tt.want {
				t.Fatalf("reason = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEvaluateOrder(t *testing.T) {
	perPurchase, daily := money.Amount(100), money.Amount(200)
	p := policy.Policy{PerPurchaseMax: &perPurchase, DailyLimit: &daily}
	for _, tt := range []struct {
		name, status string
		amount, used money.Amount
		want         policy.Decision
	}{
		{"all fail", "paused", 101, 100, policy.Decision{Reason: "agent_paused"}},
		{"both spending rules fail", "active", 101, 100, policy.Decision{Reason: "per_tx_max"}},
		{"only per-purchase fails", "active", 101, 0, policy.Decision{Reason: "per_tx_max"}},
		{"only daily fails", "active", 100, 101, policy.Decision{Reason: "daily_limit"}},
		{"all pass at limits", "active", 100, 100, policy.Decision{Allowed: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := policy.Request{AgentStatus: tt.status, Amount: tt.amount}
			if got := policy.Evaluate(p, req, policy.Usage{Today: tt.used}); got != tt.want {
				t.Fatalf("Evaluate = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestUTCDayStart(t *testing.T) {
	west := time.FixedZone("UTC-05", -5*60*60)
	at := time.Date(2026, time.November, 29, 19, 0, 0, 0, west)
	want := time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC)
	if got := policy.UTCDayStart(at); got != want {
		t.Errorf("UTCDayStart at UTC midnight = %v, want %v", got, want)
	}
	if got := policy.UTCDayStart(at.Add(-time.Nanosecond)); got != want.AddDate(0, 0, -1) {
		t.Errorf("UTCDayStart before UTC midnight = %v, want previous UTC day", got)
	}
}
