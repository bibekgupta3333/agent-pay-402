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
// A definite answer from the facilitator is a value: VerifyResult.IsValid == false or
// SettlementResponse.Success == false, with the facilitator's reason. An error means there was no
// usable answer; see ErrUnavailable, ErrTimeout, ErrBadResponse and ErrOutcomeUnknown.
type Facilitator interface {
	// Verify asks whether p pays r. It is read-only (x402-protocol.md §5), so it is safe to retry.
	Verify(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (VerifyResult, error)
	// Settle submits the authorization on chain. An error that matches ErrOutcomeUnknown means
	// the transfer may still land (D-17); it must never be treated as a failed payment.
	Settle(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.SettlementResponse, error)
	// Supported lists the (version, scheme, network) kinds the facilitator handles.
	Supported(ctx context.Context) (SupportedResult, error)
}

// Errors returned (wrapped) by HTTPClient. Match them with errors.Is; one error can match several.
var (
	// ErrUnavailable: the facilitator could not be reached or answered 5xx/429. On Verify and
	// Supported nothing happened and a retry is safe. On Settle it is returned alone only when
	// the request never left this process; otherwise it comes with ErrOutcomeUnknown.
	ErrUnavailable = errors.New("facilitator: unavailable")
	// ErrTimeout: the per-call deadline or the caller's deadline expired. Always paired with
	// ErrUnavailable (Verify, Supported, or Settle before sending) or ErrOutcomeUnknown (Settle).
	ErrTimeout = errors.New("facilitator: timeout")
	// ErrBadResponse: the facilitator answered with something we cannot trust: an unexpected
	// status, a body over MaxResponseBytes, malformed or ambiguous JSON, or a failed check.
	ErrBadResponse = errors.New("facilitator: bad response")
	// ErrOutcomeUnknown: a /settle request may have reached the facilitator and no definite
	// answer came back (timeout, dropped connection, 5xx, bad body). The authorization may still
	// be settled: keep the reservation and let the reconciler decide (D-17, D-18).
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
