package facilitator

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// Facilitator verifies and settles x402 payments (D-04). It lives here, with its implementations,
// because the gateway, the reconciler and cmd/mockfacilitator all use it (D-30 exception).
//
// An answer from the facilitator is a value: a VerifyResult (IsValid false is a definite
// rejection) or an x402.SettlementResponse. A settlement is a definite answer only when
// SettlementResponse.Definite() is true. Failed responses with a transaction hash or a reason
// such as settlement_pending, unexpected_settle_error, or a consumed nonce leave the outcome
// open (D-17, D-18). An error means there was no usable answer. See ErrUnavailable, ErrTimeout,
// ErrCanceled, ErrBadResponse, ErrOutcomeUnknown and NotSent.
type Facilitator interface {
	// Verify asks whether p pays r. It is read-only (x402-protocol.md §5), so it is safe to retry.
	Verify(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (VerifyResult, error)
	// Settle submits the authorization on chain. After a Settle error, money may be released
	// only when NotSent(err) is true; every other error matches ErrOutcomeUnknown (D-17).
	Settle(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.SettlementResponse, error)
	// Supported lists the (version, scheme, network) kinds the facilitator handles.
	Supported(ctx context.Context) (SupportedResult, error)
}

// Errors returned (wrapped) by HTTPClient. Match them with errors.Is; one error can match several.
var (
	// ErrUnavailable: no answer from the facilitator. On Verify and Supported: a transport
	// failure, 5xx or 429; nothing happened and a retry is safe. On Settle it is returned only
	// together with NotSent(err) == true, and never together with ErrOutcomeUnknown.
	ErrUnavailable = errors.New("facilitator: unavailable")
	// ErrTimeout: the per-call deadline, the caller's deadline or a network timeout expired.
	// Paired with ErrUnavailable or ErrOutcomeUnknown.
	ErrTimeout = errors.New("facilitator: timeout")
	// ErrCanceled: the caller's context was canceled. Paired with ErrUnavailable or
	// ErrOutcomeUnknown, like ErrTimeout.
	ErrCanceled = errors.New("facilitator: canceled")
	// ErrBadResponse: the facilitator answered with something we cannot trust: an unexpected
	// status, a body over MaxResponseBytes, malformed or ambiguous JSON, or a failed check.
	// On Settle it is paired with ErrOutcomeUnknown.
	ErrBadResponse = errors.New("facilitator: bad response")
	// ErrOutcomeUnknown: a /settle request may have reached the facilitator and no answer we
	// can trust came back (timeout, dropped connection, 5xx, bad body). The authorization may
	// still be settled: keep the reservation and let the reconciler decide (D-17, D-18).
	ErrOutcomeUnknown = errors.New("facilitator: settle outcome unknown")
)

// Request is the body of POST /verify and POST /settle (x402-protocol.md §5).
type Request struct {
	X402Version         int                      `json:"x402Version"`
	PaymentPayload      x402.PaymentPayload      `json:"paymentPayload"`
	PaymentRequirements x402.PaymentRequirements `json:"paymentRequirements"`
}

// VerifyResult is the /verify response (x402-protocol.md §3.3 VerifyResponse).
type VerifyResult struct {
	IsValid bool `json:"isValid"`
	// InvalidReason is a machine code (x402-protocol.md §5 error reasons); match on it, never on
	// InvalidMessage.
	InvalidReason  string                     `json:"invalidReason,omitempty"`
	InvalidMessage string                     `json:"invalidMessage,omitempty"`
	Payer          string                     `json:"payer,omitempty"`
	Extensions     map[string]json.RawMessage `json:"extensions,omitempty"`
}

// SupportedKind is one entry of the /supported "kinds" list.
type SupportedKind struct {
	X402Version int             `json:"x402Version"`
	Scheme      string          `json:"scheme"`
	Network     string          `json:"network"`
	Extra       json.RawMessage `json:"extra,omitempty"`
}

// SupportedResult is the /supported response (x402-protocol.md §5).
type SupportedResult struct {
	Kinds      []SupportedKind `json:"kinds"`
	Extensions []string        `json:"extensions,omitempty"`
	// Signers maps a CAIP-2 pattern such as "eip155:*" to the facilitator's signer addresses.
	Signers map[string][]string `json:"signers,omitempty"`
}

// Supports reports whether s lists the exact (version, scheme, network) kind.
func (s SupportedResult) Supports(version int, scheme, network string) bool {
	for _, k := range s.Kinds {
		if k.X402Version == version && k.Scheme == scheme && k.Network == network {
			return true
		}
	}
	return false
}
