package ledger

import (
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// Kind identifies the movement recorded in a journal entry.
type Kind string

const (
	KindFund     Kind = "fund"
	KindReserve  Kind = "reserve"
	KindSettle   Kind = "settle"
	KindRelease  Kind = "release"
	KindSale     Kind = "sale"
	KindReversal Kind = "reversal"
)

// Posting is a signed change to a D-10 account in atomic USDC units.
type Posting struct {
	Account string
	Amount  money.Amount
}

// Entry is a journal entry ready for validation before posting.
// Empty IDs and a zero Reverses value represent absent references.
type Entry struct {
	Kind      Kind
	PaymentID string
	SaleID    string
	Reverses  int64
	Postings  []Posting
}

var (
	// ErrInvalidReference indicates a missing ID required by a builder.
	ErrInvalidReference = errors.New("ledger: invalid reference")
	// ErrInvalidPosting indicates a posting with an empty account or zero amount.
	ErrInvalidPosting = errors.New("ledger: invalid posting")
	// ErrUnbalanced indicates an entry with fewer than two postings or a nonzero total.
	ErrUnbalanced = errors.New("ledger: unbalanced entry")
)

const (
	treasury     = "treasury"
	chainInbound = "chain:inbound"
	available    = ":available"
	reserved     = ":reserved"
	spent        = ":spent"
)

// FundEntry moves funds from treasury to the agent's available account.
func FundEntry(agentID string, amount money.Amount) (Entry, error) {
	if strings.TrimSpace(agentID) == "" {
		return Entry{}, fmt.Errorf("%w: agent ID is required", ErrInvalidReference)
	}
	return transfer(Entry{Kind: KindFund}, treasury, "agent:"+agentID+available, amount)
}

// ReserveEntry moves available funds into the agent's reserved account for a payment.
func ReserveEntry(paymentID, agentID string, amount money.Amount) (Entry, error) {
	return paymentEntry(KindReserve, paymentID, agentID, available, reserved, amount)
}

// SettleEntry moves the payment's reserved funds into the agent's spent account.
func SettleEntry(paymentID, agentID string, amount money.Amount) (Entry, error) {
	return paymentEntry(KindSettle, paymentID, agentID, reserved, spent, amount)
}

// ReleaseEntry moves the payment's reserved funds back into the agent's available account.
func ReleaseEntry(paymentID, agentID string, amount money.Amount) (Entry, error) {
	return paymentEntry(KindRelease, paymentID, agentID, reserved, available, amount)
}

// RevenueEntry moves inbound chain funds into the merchant's revenue account for a sale.
func RevenueEntry(saleID, merchantID string, amount money.Amount) (Entry, error) {
	if strings.TrimSpace(saleID) == "" || strings.TrimSpace(merchantID) == "" {
		return Entry{}, fmt.Errorf("%w: sale and merchant IDs are required", ErrInvalidReference)
	}
	return transfer(Entry{Kind: KindSale, SaleID: saleID}, chainInbound, "merchant:"+merchantID+":revenue", amount)
}

// ReversalEntry creates a correction linked to the original journal row (D-09).
// It retains the original payment or sale reference and negates each posting.
func ReversalEntry(entryID int64, original Entry) (Entry, error) {
	if entryID <= 0 {
		return Entry{}, fmt.Errorf("%w: reversal requires a positive journal entry ID", ErrInvalidReference)
	}
	if err := Balanced(original); err != nil {
		return Entry{}, fmt.Errorf("reverse journal entry: %w", err)
	}

	postings := make([]Posting, len(original.Postings))
	for i, posting := range original.Postings {
		amount, err := posting.Amount.Neg()
		if err != nil {
			return Entry{}, fmt.Errorf("reverse posting %d: %w", i, err)
		}
		postings[i] = Posting{Account: posting.Account, Amount: amount}
	}
	return Entry{
		Kind:      KindReversal,
		PaymentID: original.PaymentID,
		SaleID:    original.SaleID,
		Reverses:  entryID,
		Postings:  postings,
	}, nil
}

// Balanced checks the D-09 posting invariant before an entry is persisted.
func Balanced(entry Entry) error {
	if len(entry.Postings) < 2 {
		return fmt.Errorf("%w: need at least two postings", ErrUnbalanced)
	}

	// Sum exactly so even a running total outside int64 cannot change the result.
	var total, amount big.Int
	for i, posting := range entry.Postings {
		if strings.TrimSpace(posting.Account) == "" || posting.Amount.IsZero() {
			return fmt.Errorf("%w at index %d: account and nonzero amount are required", ErrInvalidPosting, i)
		}
		total.Add(&total, amount.SetInt64(int64(posting.Amount)))
	}
	if total.Sign() != 0 {
		return fmt.Errorf("%w: posting sum is %s", ErrUnbalanced, &total)
	}
	return nil
}

func paymentEntry(kind Kind, paymentID, agentID, from, to string, amount money.Amount) (Entry, error) {
	if strings.TrimSpace(paymentID) == "" || strings.TrimSpace(agentID) == "" {
		return Entry{}, fmt.Errorf("%w: payment and agent IDs are required", ErrInvalidReference)
	}
	prefix := "agent:" + agentID
	return transfer(Entry{Kind: kind, PaymentID: paymentID}, prefix+from, prefix+to, amount)
}

func transfer(entry Entry, from, to string, amount money.Amount) (Entry, error) {
	if !amount.IsPositive() {
		return Entry{}, fmt.Errorf("build %s entry: %w", entry.Kind, money.ErrNotPositive)
	}
	// Negation fits because the movement amount is strictly positive.
	entry.Postings = []Posting{
		{Account: from, Amount: -amount},
		{Account: to, Amount: amount},
	}
	return entry, nil
}
