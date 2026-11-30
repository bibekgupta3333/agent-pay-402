package store

import (
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

// PaymentSummary is the payment metadata shared by the operator's read views.
type PaymentSummary struct {
	ID           string        `json:"id"`
	AgentID      string        `json:"agent_id"`
	ServiceID    string        `json:"service_id"`
	State        payment.State `json:"state"`
	Amount       money.Amount  `json:"amount"`
	CreatedAt    time.Time     `json:"created_at"`
	DenialReason *string       `json:"denial_reason"`
}

// PaymentSummaryColumns matches PaymentSummary's field order for positional scans.
const PaymentSummaryColumns = `id::text, agent_id::text, service_id::text, state, amount, created_at, denial_reason`
