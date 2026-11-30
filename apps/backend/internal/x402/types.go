package x402

import (
	"encoding/json"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// Protocol constants (D-03, docs/x402-protocol.md §2 and §7).
const (
	// Version is the only x402Version we speak. V1 is not implemented (x402-protocol.md §8).
	Version = 2
	// SchemeExact is the only payment scheme we accept: pay exactly `amount` (EXACT).
	SchemeExact = "exact"
	// NetworkBaseSepolia is the CAIP-2 id of Base Sepolia, our only network (D-06).
	NetworkBaseSepolia = "eip155:84532"
	// USDCBaseSepolia is the USDC contract on Base Sepolia (x402-protocol.md §7).
	USDCBaseSepolia = "0x036CbD53842c5426634e7929541eC2318f3dCF7e"
)

// HTTP header names (x402-protocol.md §2). Values are base64 of the JSON types below.
const (
	HeaderPaymentRequired  = "PAYMENT-REQUIRED"
	HeaderPaymentSignature = "PAYMENT-SIGNATURE"
	HeaderPaymentResponse  = "PAYMENT-RESPONSE"
)

// PaymentRequired is the body of the PAYMENT-REQUIRED header a seller sends with a 402
// (x402-protocol.md §3.1, SPEC §5.1).
type PaymentRequired struct {
	// X402Version must be 2 (§3.1).
	X402Version int `json:"x402Version"`
	// Error is an optional human-readable reason for the 402 (§3.1).
	Error string `json:"error,omitempty"`
	// Resource describes what is being paid for (§3.1).
	Resource ResourceInfo `json:"resource"`
	// Accepts lists the payment options; the client picks one (§3.1).
	Accepts []PaymentRequirements `json:"accepts"`
	// Extensions maps an extension id to its {info, schema}; kept raw so unknown keys round-trip (§3.1, §10).
	Extensions map[string]json.RawMessage `json:"extensions,omitempty"`
}

// ResourceInfo identifies the paid resource (x402-protocol.md §3.1, SPEC §5.1).
type ResourceInfo struct {
	// URL of the resource (required, §3.1).
	URL string `json:"url"`
	// Description is optional free text (§3.1).
	Description string `json:"description,omitempty"`
	// MimeType of the resource's response (optional, §3.1).
	MimeType string `json:"mimeType,omitempty"`
	// ServiceName is an optional short name, at most 32 ASCII characters (§3.1).
	ServiceName string `json:"serviceName,omitempty"`
	// Tags are optional, at most 5 (§3.1).
	Tags []string `json:"tags,omitempty"`
	// IconURL is an optional icon (§3.1).
	IconURL string `json:"iconUrl,omitempty"`
}

// PaymentRequirements is one entry of PaymentRequired.Accepts, echoed back as PaymentPayload.Accepted
// (x402-protocol.md §3.1, SPEC §5.1).
type PaymentRequirements struct {
	// Scheme must be "exact" (§3.1, D-03).
	Scheme string `json:"scheme"`
	// Network is a CAIP-2 id; we accept only "eip155:84532" (§3.1, D-06).
	Network string `json:"network"`
	// Amount is the price in atomic USDC units as a decimal string, e.g. "10000" = $0.01 (§3.1, D-08).
	Amount money.Amount `json:"amount"`
	// Asset is the token contract address (§3.1).
	Asset string `json:"asset"`
	// PayTo is the recipient address (§3.1).
	PayTo string `json:"payTo"`
	// MaxTimeoutSeconds is the maximum time for payment completion; a JSON number (§3.1).
	MaxTimeoutSeconds int64 `json:"maxTimeoutSeconds"`
	// Extra carries the EIP-712 domain name/version for exact/EIP-3009 (§3.1, EXACT-EVM §1).
	Extra Extra `json:"extra"`
	// Unknown holds any other keys as received, so an echoed `accepted` keeps them: the reference
	// seller deep-compares `accepted` against what it advertised (x402-protocol.md §9 q1).
	Unknown map[string]json.RawMessage `json:"-"`
}

// Extra is PaymentRequirements.extra for the exact scheme on EVM (x402-protocol.md §3.1, §4).
type Extra struct {
	// Name is the token's EIP-712 domain name; "USDC" on Base Sepolia (§3.1, §7).
	Name string `json:"name"`
	// Version is the token's EIP-712 domain version; "2" on Base Sepolia (§3.1, §7).
	Version string `json:"version"`
	// AssetTransferMethod is optional; absent means "eip3009" (§3.1).
	AssetTransferMethod string `json:"assetTransferMethod,omitempty"`
	// PaymentFlow is optional; absent means "authorization" (§3.1, §6).
	PaymentFlow string `json:"paymentFlow,omitempty"`
	// Unknown holds any other keys (e.g. a facilitator's "feePayer") as received; they must be
	// echoed in `accepted` or the reference seller finds no matching requirement.
	Unknown map[string]json.RawMessage `json:"-"`
}

// PaymentPayload is the body of the PAYMENT-SIGNATURE header a buyer sends on the paid retry
// (x402-protocol.md §3.2, SPEC §5.2).
type PaymentPayload struct {
	// X402Version must be 2 (§3.2).
	X402Version int `json:"x402Version"`
	// Resource optionally echoes PaymentRequired.Resource (§3.2).
	Resource *ResourceInfo `json:"resource,omitempty"`
	// Accepted is the chosen PaymentRequired.Accepts entry, echoed (§3.2).
	Accepted PaymentRequirements `json:"accepted"`
	// Payload is the exact/EVM signed authorization (§3.2).
	Payload ExactPayload `json:"payload"`
	// Extensions must echo the server's extension info; may append, may not remove (§3.2).
	Extensions map[string]json.RawMessage `json:"extensions,omitempty"`
}

// ExactPayload is PaymentPayload.payload for the exact scheme on EVM (x402-protocol.md §3.2, §4).
type ExactPayload struct {
	// Signature is the 65-byte EIP-712 signature as "0x" + hex of r‖s‖v, v ∈ {27, 28} (§3.2, §4).
	Signature string `json:"signature"`
	// Authorization is the signed EIP-3009 TransferWithAuthorization message (§3.2, §4).
	Authorization Authorization `json:"authorization"`
}

// Authorization is the EIP-3009 TransferWithAuthorization message; every field is a JSON string
// (x402-protocol.md §3.2, §4).
type Authorization struct {
	// From is the payer address (§3.2).
	From string `json:"from"`
	// To is the recipient; must equal PaymentRequirements.PayTo (§3.2, §4).
	To string `json:"to"`
	// Value is in atomic USDC units; must equal PaymentRequirements.Amount exactly (§3.2, §4, D-08).
	Value money.Amount `json:"value"`
	// ValidAfter is the Unix second from which the authorization is valid; the reference client sends 0 (§3.2, §4).
	ValidAfter Timestamp `json:"validAfter"`
	// ValidBefore is the Unix second at which the authorization expires (§3.2, §4, D-19).
	ValidBefore Timestamp `json:"validBefore"`
	// Nonce is "0x" + 64 hex chars (32 bytes), one per payment, reused on every retry (§3.2, D-16).
	Nonce string `json:"nonce"`
}

// SettlementResponse is the body of the PAYMENT-RESPONSE header on the final response
// (x402-protocol.md §3.3, SPEC §5.3).
type SettlementResponse struct {
	// Success reports whether the payment settled (§3.3).
	Success bool `json:"success"`
	// ErrorReason is a machine code; match on it, never on ErrorMessage (§3.3, SPEC §9).
	ErrorReason string `json:"errorReason,omitempty"`
	// ErrorMessage is optional free text (§3.3).
	ErrorMessage string `json:"errorMessage,omitempty"`
	// Payer is the payer address (optional, §3.3).
	Payer string `json:"payer,omitempty"`
	// Transaction is the tx hash, or "" if nothing was broadcast; always present (§3.3, §10).
	// It is non-empty when ErrorReason is "settlement_pending".
	Transaction string `json:"transaction"`
	// Network is the CAIP-2 network id (§3.3).
	Network string `json:"network"`
	// Amount is the amount actually settled, if reported (optional, §3.3, D-08).
	Amount *money.Amount `json:"amount,omitempty"`
	// Extensions is optional (§3.3).
	Extensions map[string]json.RawMessage `json:"extensions,omitempty"`
}

// Error reasons that leave a failed settlement open: the transfer may still land
// (x402-protocol.md §5, §6).
const (
	ReasonSettlementPending     = "settlement_pending"
	ReasonUnexpectedSettleError = "unexpected_settle_error"
	// ReasonNonceAlreadyUsed may reflect an earlier settlement of this same authorization.
	ReasonNonceAlreadyUsed = "invalid_exact_evm_nonce_already_used"
)

// Definite reports whether a validated response is final. A failure with a transaction hash
// or an ambiguous reason stays UNKNOWN until the reconciler decides (D-17, D-18).
func (s SettlementResponse) Definite() bool {
	if s.Success {
		return true
	}
	switch s.ErrorReason {
	case ReasonSettlementPending, ReasonUnexpectedSettleError, ReasonNonceAlreadyUsed:
		return false
	}
	return s.Transaction == ""
}
