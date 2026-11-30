package ledger_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

type builderCase struct {
	kind      ledger.Kind
	build     func(money.Amount) (ledger.Entry, error)
	paymentID string
	saleID    string
	from      string
	to        string
}

func builderCases() []builderCase {
	return []builderCase{
		{kind: ledger.KindFund, from: "treasury", to: "agent:a:available",
			build: func(amount money.Amount) (ledger.Entry, error) { return ledger.FundEntry("a", amount) }},
		{kind: ledger.KindReserve, paymentID: "p", from: "agent:a:available", to: "agent:a:reserved",
			build: func(amount money.Amount) (ledger.Entry, error) { return ledger.ReserveEntry("p", "a", amount) }},
		{kind: ledger.KindSettle, paymentID: "p", from: "agent:a:reserved", to: "agent:a:spent",
			build: func(amount money.Amount) (ledger.Entry, error) { return ledger.SettleEntry("p", "a", amount) }},
		{kind: ledger.KindRelease, paymentID: "p", from: "agent:a:reserved", to: "agent:a:available",
			build: func(amount money.Amount) (ledger.Entry, error) { return ledger.ReleaseEntry("p", "a", amount) }},
		{kind: ledger.KindSale, saleID: "s", from: "chain:inbound", to: "merchant:m:revenue",
			build: func(amount money.Amount) (ledger.Entry, error) { return ledger.RevenueEntry("s", "m", amount) }},
	}
}

func TestBuildersSumToZero(t *testing.T) {
	for _, tc := range builderCases() {
		t.Run(string(tc.kind), func(t *testing.T) {
			for _, amount := range []money.Amount{money.Unit, money.USDC, money.Max} {
				entry, err := tc.build(amount)
				if err != nil {
					t.Fatalf("build amount %d: %v", amount, err)
				}
				if err := ledger.Balanced(entry); err != nil {
					t.Errorf("validate amount %d: %v", amount, err)
				}
			}
		})
	}
}

func TestBuilderAccounts(t *testing.T) {
	const amount = 50_000 * money.Unit
	for _, tc := range builderCases() {
		t.Run(string(tc.kind), func(t *testing.T) {
			entry, err := tc.build(amount)
			if err != nil {
				t.Fatal(err)
			}
			if entry.Kind != tc.kind || entry.PaymentID != tc.paymentID || entry.SaleID != tc.saleID || entry.Reverses != 0 {
				t.Errorf("incorrect metadata: %+v", entry)
			}
			want := []ledger.Posting{{Account: tc.from, Amount: -amount}, {Account: tc.to, Amount: amount}}
			if !slices.Equal(entry.Postings, want) {
				t.Errorf("postings = %v, want %v", entry.Postings, want)
			}
		})
	}
}

func TestBuildersRejectNonpositiveAmounts(t *testing.T) {
	for _, tc := range builderCases() {
		t.Run(string(tc.kind), func(t *testing.T) {
			for _, amount := range []money.Amount{0, -money.Unit, money.Min} {
				if _, err := tc.build(amount); !errors.Is(err, money.ErrNotPositive) {
					t.Errorf("build amount %d: got %v, want %v", amount, err, money.ErrNotPositive)
				}
			}
		})
	}
}

func TestBuildersRequireReferences(t *testing.T) {
	tests := []struct {
		name  string
		build func() (ledger.Entry, error)
	}{
		{"fund agent", func() (ledger.Entry, error) { return ledger.FundEntry(" ", money.Unit) }},
		{"reserve payment", func() (ledger.Entry, error) { return ledger.ReserveEntry("", "a", money.Unit) }},
		{"settle agent", func() (ledger.Entry, error) { return ledger.SettleEntry("p", "", money.Unit) }},
		{"release payment", func() (ledger.Entry, error) { return ledger.ReleaseEntry("", "a", money.Unit) }},
		{"revenue sale", func() (ledger.Entry, error) { return ledger.RevenueEntry("", "m", money.Unit) }},
		{"revenue merchant", func() (ledger.Entry, error) { return ledger.RevenueEntry("s", "", money.Unit) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.build(); !errors.Is(err, ledger.ErrInvalidReference) {
				t.Errorf("got %v, want %v", err, ledger.ErrInvalidReference)
			}
		})
	}
}

func TestBalanced(t *testing.T) {
	tests := []struct {
		name    string
		amounts []money.Amount
		want    error
	}{
		{"empty", nil, ledger.ErrUnbalanced},
		{"single posting", []money.Amount{1}, ledger.ErrUnbalanced},
		{"ordinary imbalance", []money.Amount{-2, 1}, ledger.ErrUnbalanced},
		{"zero posting", []money.Amount{0, -1, 1}, ledger.ErrInvalidPosting},
		{"outside int64 with zero total", []money.Amount{money.Max, money.Max, -money.Max, -money.Max}, nil},
		{"outside int64 with zero total reordered", []money.Amount{-money.Max, -money.Max, money.Max, money.Max}, nil},
		{"wraparound would mask imbalance", []money.Amount{money.Max, money.Max, 2}, ledger.ErrUnbalanced},
		{"minimum posting", []money.Amount{money.Min, money.Max, 1}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			postings := make([]ledger.Posting, len(tc.amounts))
			for i, amount := range tc.amounts {
				postings[i] = ledger.Posting{Account: "account", Amount: amount}
			}
			if err := ledger.Balanced(ledger.Entry{Postings: postings}); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}

	entry := ledger.Entry{Postings: []ledger.Posting{{Account: " ", Amount: -1}, {Account: "valid", Amount: 1}}}
	if err := ledger.Balanced(entry); !errors.Is(err, ledger.ErrInvalidPosting) {
		t.Errorf("blank account: got %v, want %v", err, ledger.ErrInvalidPosting)
	}
}

func TestReversalEntry(t *testing.T) {
	for _, tc := range builderCases() {
		t.Run(string(tc.kind), func(t *testing.T) {
			original, err := tc.build(money.Max)
			if err != nil {
				t.Fatal(err)
			}
			reversal, err := ledger.ReversalEntry(42, original)
			if err != nil {
				t.Fatal(err)
			}
			if err := ledger.Balanced(reversal); err != nil {
				t.Fatal(err)
			}
			if reversal.Kind != ledger.KindReversal || reversal.Reverses != 42 ||
				reversal.PaymentID != original.PaymentID || reversal.SaleID != original.SaleID {
				t.Errorf("incorrect reversal metadata: %+v", reversal)
			}
			want := []ledger.Posting{{Account: tc.from, Amount: money.Max}, {Account: tc.to, Amount: -money.Max}}
			if !slices.Equal(reversal.Postings, want) {
				t.Errorf("reversal postings = %v, want %v", reversal.Postings, want)
			}
			reversal.Postings[0].Amount = 0
			if original.Postings[0].Amount != -money.Max {
				t.Errorf("reversing changed the original posting: %v", original.Postings[0])
			}
		})
	}
}

func TestReversalEntryRejectsInvalidInput(t *testing.T) {
	original := ledger.Entry{Postings: []ledger.Posting{
		{Account: "debit", Amount: money.Min},
		{Account: "credit", Amount: money.Max},
		{Account: "credit", Amount: money.Unit},
	}}
	tests := []struct {
		name  string
		id    int64
		entry ledger.Entry
		want  error
	}{
		{"missing original ID", 0, original, ledger.ErrInvalidReference},
		{"unbalanced original", 1, ledger.Entry{}, ledger.ErrUnbalanced},
		{"negation overflow", 1, original, money.ErrOverflow},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ledger.ReversalEntry(tc.id, tc.entry); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}
}
