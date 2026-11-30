package mockfac

import (
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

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

	mu          sync.Mutex
	genesis     int64
	tip         uint64
	used        map[authKey]int
	byHash      map[common.Hash]int
	settlements []chainSettlement

	scenario      Scenario
	scenarioCount int
	lostByPayer   map[common.Address]time.Time
}

// NewFacilitator returns a mock with an empty record. Time comes only from clk (D-32).
func NewFacilitator(clk clock.Clock) *Facilitator {
	if clk == nil {
		panic("mockfac.NewFacilitator: clock is required")
	}
	return &Facilitator{
		clock: clk, genesis: clk.Now().Add(-initialTip * time.Second).Unix(), tip: initialTip,
		used: make(map[authKey]int), byHash: make(map[common.Hash]int), scenario: ScenarioOK,
	}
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

// Settle re-runs every check, then records (payer, nonce) as used in the same critical section that
// checks it, so two concurrent settles of one authorization cannot both succeed: the second gets
// invalid_exact_evm_nonce_already_used, exactly like the USDC contract (D-16, x402-protocol.md §6 "Replay").
// The transaction hash is fake but deterministic (TxHash).
func (f *Facilitator) Settle(req Request) x402.SettlementResponse {
	payer := payerOf(req)
	fail := func(reason, msg string) x402.SettlementResponse {
		return x402.SettlementResponse{ErrorReason: reason, ErrorMessage: msg, Payer: payer, Network: x402.NetworkBaseSepolia}
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	now := f.clock.Now()
	block := f.advanceTip(now)
	c, rej := Check(req, now)
	if rej != nil {
		return fail(rej.Reason, rej.Message)
	}
	k := authKey{c.Payer, c.Nonce}
	if _, dup := f.used[k]; dup {
		return fail(ReasonNonceUsed, "authorization is used or canceled")
	}

	tx := TxHash(c.Payer, c.Nonce)
	index := len(f.settlements)
	f.used[k] = index
	f.byHash[tx] = index
	f.settlements = append(f.settlements, chainSettlement{
		auth: k, hash: tx, block: block,
		payTo:  common.HexToAddress(req.PaymentPayload.Payload.Authorization.To),
		amount: c.Value,
	})
	amount := c.Value
	return x402.SettlementResponse{
		Success: true, Payer: payer, Transaction: tx.Hex(), Network: x402.NetworkBaseSepolia, Amount: &amount,
	}
}

// TxHash is the mock's fake transaction hash for an authorization: keccak256(payer ‖ nonce). Deterministic,
// so a test can predict it and the fake chain view can find the record by it. Pure.
func TxHash(payer common.Address, nonce [32]byte) common.Hash {
	return crypto.Keccak256Hash(payer.Bytes(), nonce[:])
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
