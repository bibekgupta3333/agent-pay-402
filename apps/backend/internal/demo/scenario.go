package demo

import (
	"strconv"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

const (
	ResearchAgent     = "research-agent"
	DuplicateRetry    = "duplicate-retry"
	ConcurrentBurst   = "concurrent-burst"
	SettlementTimeout = "settlement-timeout"

	marketDataID = "0193a0b1-1111-7000-8000-000000000001"
	newsID       = "0193a0b1-1111-7000-8000-000000000003"
	sentimentID  = "0193a0b1-1111-7000-8000-000000000004"
	premiumID    = "0193a0b1-1111-7000-8000-000000000005"

	resetBudget    = money.USDC
	perPurchaseMax = 500_000 * money.Unit
	dailyLimit     = 5 * money.USDC
)

type batch struct {
	serviceID string
	label     string
	count     int
	sameKey   bool // Run a serial replay after the parallel attempts.
}

type scenario struct {
	funding  money.Amount
	batches  []batch
	expected []Expectation
}

func plan(name string) (scenario, bool) {
	market := batch{serviceID: marketDataID, label: "market-data", count: 1}
	switch name {
	case ResearchAgent:
		return scenario{resetBudget, []batch{
			market,
			{serviceID: newsID, label: "news", count: 1},
			{serviceID: sentimentID, label: "sentiment", count: 1},
			{serviceID: premiumID, label: "premium-report", count: 1},
		}, []Expectation{
			{"matches_purchase_contract", "4", ""},
			{"matching_research_payments", "4", ""},
			{"settled_count", "3", "INV-4"}, {"denied_count", "1", ""},
			{"settlement_entries", "3", "INV-4"}, {"payment_rows", "4", ""},
			{"spent", "220000", "INV-3"}, {"available", "780000", "INV-2"},
		}}, true
	case DuplicateRetry:
		market.count, market.sameKey = 5, true
		return scenario{resetBudget, []batch{market}, []Expectation{
			{"matches_purchase_contract", "6", ""},
			{"identical_successful_responses", "true", "INV-4"},
			{"replay_header", "true", ""},
			{"settled_count", "1", "INV-4"}, {"denied_count", "0", ""},
			{"settlement_entries", "1", "INV-4"}, {"payment_rows", "1", "INV-4"},
			{"spent", "50000", "INV-3"}, {"available", "950000", "INV-2"},
		}}, true
	case SettlementTimeout:
		return scenario{resetBudget, nil, []Expectation{
			{"initial_state", "UNKNOWN", "INV-7"}, {"reserved_while_unknown", "50000", "INV-7"},
			{"reconciled_state", "SETTLED", "INV-6"}, {"chain_resolution", "true", "INV-6"},
			{"terminal_replay", "true", "INV-4"}, {"mock_settlements", "1", "INV-4"},
			{"settled_count", "1", "INV-4"}, {"denied_count", "0", ""},
			{"settlement_entries", "1", "INV-4"}, {"payment_rows", "1", "INV-4"},
			{"spent", "50000", "INV-3"}, {"available", "950000", "INV-2"},
		}}, true
	case ConcurrentBurst:
		market.count = 50
		return scenario{200_000 * money.Unit, []batch{market}, []Expectation{
			{"matches_purchase_contract", "50", ""},
			{"settled_count", "4", "INV-3"}, {"denied_count", "46", "INV-3"},
			{"settlement_entries", "4", "INV-4"}, {"payment_rows", "50", ""},
			{"insufficient_budget", "46", "INV-3"},
			{"spent", "200000", "INV-3"}, {"available", "0", "INV-3"},
		}}, true
	default:
		return scenario{}, false
	}
}

// Expectation describes one exact outcome. An empty invariant is serialized as null.
type Expectation struct {
	Name, Value, Invariant string
}

type Check struct {
	Name      string  `json:"name"`
	Expected  string  `json:"expected"`
	Actual    string  `json:"actual"`
	Passed    bool    `json:"passed"`
	Invariant *string `json:"invariant"`
}

// Compare reports every result, including missing observations, in expectation order.
func Compare(expected []Expectation, observed map[string]string) []Check {
	checks := make([]Check, 0, len(expected))
	for _, want := range expected {
		actual, found := observed[want.Name]
		if !found {
			actual = "missing"
		}
		check := Check{Name: want.Name, Expected: want.Value, Actual: actual, Passed: found && want.Value == actual}
		if want.Invariant != "" {
			check.Invariant = &want.Invariant
		}
		checks = append(checks, check)
	}
	return checks
}

func expectBudgetAndAudit(expected []Expectation) []Expectation {
	expected = append(expected, Expectation{"reserved", "0", "INV-3"}, Expectation{"denied_journal_entries", "0", "INV-2"})
	for i := 1; i <= 6; i++ {
		invariant := "INV-" + strconv.Itoa(i)
		expected = append(expected, Expectation{"audit_" + invariant, "0", invariant})
	}
	return expected
}
