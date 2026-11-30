// Package purchase contains the small persisted API slice for agent purchase requests.
// The processor is injected so the HTTP and idempotency path can be exercised without funds.
package purchase

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// State is the externally visible state of a purchase submission.
type State string

const (
	StatePending State = "PENDING"
	StateUnknown State = "UNKNOWN"
	StateSettled State = "SETTLED"
	StateDenied  State = "DENIED"
	StateFailed  State = "FAILED"
)

// Errors returned by the purchase service and repository.
var (
	ErrNotFound            = errors.New("purchase not found")
	ErrIdempotencyConflict = errors.New("idempotency key reused with a different request")
	ErrRequestInProgress   = errors.New("purchase with this idempotency key is still in progress")
	ErrInvalidRequest      = errors.New("invalid purchase request")
	ErrPriceExceedsMax     = errors.New("service price exceeds max_amount")
	ErrPaymentFailed       = errors.New("payment failed before settlement")
)

// Request is the accepted POST /v1/purchases body.
type Request struct {
	ServiceID string          `json:"service_id"`
	Request   json.RawMessage `json:"request"`
	MaxAmount string          `json:"max_amount,omitempty"`
}

// Payment is the minimal payment view expected by the existing Python client.
type Payment struct {
	ID           string       `json:"id"`
	AgentID      string       `json:"-"`
	ServiceID    string       `json:"service_id"`
	State        State        `json:"state"`
	Amount       money.Amount `json:"amount"`
	Network      string       `json:"network"`
	Asset        string       `json:"asset"`
	PayTo        string       `json:"pay_to"`
	Payer        *string      `json:"payer"`
	TxHash       *string      `json:"tx_hash"`
	CreatedAt    time.Time    `json:"created_at"`
	SettledAt    *time.Time   `json:"settled_at"`
	DenialReason *string      `json:"denial_reason,omitempty"`
}

// UpstreamResponse is returned only when the fake processor confirms completion.
type UpstreamResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body,omitempty"`
}

// Envelope is the purchase response used for both POST and GET.
type Envelope struct {
	Payment  Payment           `json:"payment"`
	Response *UpstreamResponse `json:"response,omitempty"`
}

// Repository persists a request and its idempotency claim together before processing.
type Repository interface {
	FindByKey(ctx context.Context, agentID, key string) (Payment, *UpstreamResponse, [32]byte, bool, error)
	Create(ctx context.Context, p Payment, key string, requestHash [32]byte, request json.RawMessage) (Payment, *UpstreamResponse, bool, error)
	Complete(ctx context.Context, agentID, id string, state State, response *UpstreamResponse, payer, txHash *string, settledAt *time.Time) (Payment, error)
	MarkUnknown(ctx context.Context, agentID, id string, payer, txHash *string, updatedAt time.Time) (Payment, error)
	Abort(ctx context.Context, agentID, id string) error
	Get(ctx context.Context, agentID, id string) (Payment, *UpstreamResponse, error)
}

// Outcome is the processor's observed result. Pending means the external outcome is unknown.
type Outcome struct {
	State    State
	Response *UpstreamResponse
	Payer    *string
	TxHash   *string
	Reason   string
}

// Processor performs the payment work after the idempotency claim is durable.
type Processor interface {
	Process(ctx context.Context, p Payment, request json.RawMessage) (Outcome, error)
}

// FakeProcessor is an injectable sandbox processor. Its zero value reports pending, which is
// safe when the caller cannot establish an external payment outcome.
type FakeProcessor struct {
	Outcome Outcome
}

// Process returns the configured fake outcome without making network or chain calls.
func (f FakeProcessor) Process(context.Context, Payment, json.RawMessage) (Outcome, error) {
	if f.Outcome.State == "" {
		return Outcome{State: StatePending}, nil
	}
	return f.Outcome, nil
}
