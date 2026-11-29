package mockfac

import (
	"sync"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// VerifyResponse is the body of POST /verify (x402-protocol.md §3.3, SPEC §5.4).
type VerifyResponse struct {
	IsValid        bool   `json:"isValid"`
	InvalidReason  string `json:"invalidReason,omitempty"`
	InvalidMessage string `json:"invalidMessage,omitempty"`
	Payer          string `json:"payer,omitempty"`
}

// authKey identifies an EIP-3009 authorization the way the USDC contract does: (authorizer, nonce).
type authKey struct {
	payer common.Address
	nonce [32]byte
}

// Facilitator is the mock's state: the record of used authorizations (its fake chain) behind one mutex.
// It is safe for concurrent use.
type Facilitator struct {
	clock clock.Clock

	mu   sync.Mutex
	used map[authKey]common.Hash // (payer, nonce) → fake tx hash
}

// NewFacilitator returns a mock with an empty record. Time comes only from clk (D-32).
func NewFacilitator(clk clock.Clock) *Facilitator {
	if clk == nil {
		panic("mockfac.NewFacilitator: clock is required")
	}
	return &Facilitator{clock: clk, used: map[authKey]common.Hash{}}
}

// Verify runs every check, including that the nonce is unused, and writes nothing (SPEC §7.1: /verify is
// read-only).
func (f *Facilitator) Verify(req Request) VerifyResponse {
	payer := payerOf(req)
	c, rej := Check(req, f.clock.Now())
	if rej != nil {
		return VerifyResponse{InvalidReason: rej.Reason, InvalidMessage: rej.Message, Payer: payer}
	}
	if f.AuthorizationState(c.Payer, c.Nonce) {
		return VerifyResponse{InvalidReason: ReasonNonceUsed, InvalidMessage: "authorization is used or canceled", Payer: payer}
	}
	return VerifyResponse{IsValid: true, Payer: payer}
}

// AuthorizationState mirrors USDC authorizationState(authorizer, nonce): true once the nonce is used.
func (f *Facilitator) AuthorizationState(payer common.Address, nonce [32]byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.used[authKey{payer, nonce}]
	return ok
}

// payerOf returns authorization.from in EIP-55 form when it is an address, for the response's payer field.
func payerOf(req Request) string {
	from := req.PaymentPayload.Payload.Authorization.From
	if !common.IsHexAddress(from) {
		return ""
	}
	return common.HexToAddress(from).Hex()
}

// SignerAddress is the address the mock claims to settle from in /supported. It holds no key and sends
// no transaction; the value only gives the field a well-formed address.
const SignerAddress = "0x000000000000000000000000000000000000fac1"

// SupportedKind is one entry of /supported's kinds (x402-protocol.md §5).
type SupportedKind struct {
	X402Version int    `json:"x402Version"`
	Scheme      string `json:"scheme"`
	Network     string `json:"network"`
}

// SupportedResponse is the body of GET /supported (x402-protocol.md §5).
type SupportedResponse struct {
	Kinds      []SupportedKind     `json:"kinds"`
	Extensions []string            `json:"extensions"`
	Signers    map[string][]string `json:"signers"`
}

// Supported lists the one kind the mock handles: v2 exact on Base Sepolia (D-03, D-06).
func Supported() SupportedResponse {
	return SupportedResponse{
		Kinds:      []SupportedKind{{X402Version: x402.Version, Scheme: x402.SchemeExact, Network: x402.NetworkBaseSepolia}},
		Extensions: []string{},
		Signers:    map[string][]string{"eip155:*": {common.HexToAddress(SignerAddress).Hex()}},
	}
}
