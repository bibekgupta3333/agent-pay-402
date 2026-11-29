package mockfac

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// Reason codes the mock returns in invalidReason / errorReason. They are the spec's core codes plus the
// reference EVM facilitator's (x402-protocol.md §5), so clients map them exactly as they would the real one.
const (
	ReasonInvalidPayload      = "invalid_payload"
	ReasonInvalidRequirements = "invalid_payment_requirements"
	ReasonInvalidVersion      = "invalid_x402_version"
	ReasonUnsupportedScheme   = "unsupported_scheme"
	ReasonInvalidScheme       = "invalid_scheme"
	ReasonInvalidNetwork      = "invalid_network"
	ReasonRecipientMismatch   = "invalid_exact_evm_payload_recipient_mismatch"
	ReasonValueMismatch       = "invalid_exact_evm_payload_authorization_value_mismatch"
	ReasonValidAfter          = "invalid_exact_evm_payload_authorization_valid_after"
	ReasonValidBefore         = "invalid_exact_evm_payload_authorization_valid_before"
	ReasonSignature           = "invalid_exact_evm_payload_signature"
	ReasonNonCanonical        = "invalid_exact_evm_non_canonical_signature"
	ReasonTokenName           = "invalid_exact_evm_token_name_mismatch"
	ReasonTokenVersion        = "invalid_exact_evm_token_version_mismatch"
	ReasonNonceUsed           = "invalid_exact_evm_nonce_already_used"
)

// Request is the body of POST /verify and POST /settle (x402-protocol.md §5).
type Request struct {
	X402Version         int                      `json:"x402Version"`
	PaymentPayload      x402.PaymentPayload      `json:"paymentPayload"`
	PaymentRequirements x402.PaymentRequirements `json:"paymentRequirements"`
}

// Rejection is a failed check: a machine reason code and a human message.
type Rejection struct {
	Reason  string
	Message string
}

func (r *Rejection) Error() string { return r.Reason + ": " + r.Message }

func reject(reason string, err error) *Rejection {
	return &Rejection{Reason: reason, Message: err.Error()}
}

// Checked is a request that passed every stateless check; only the nonce's state is left to look up.
type Checked struct {
	Payer common.Address
	Nonce [32]byte
	Value money.Amount
}

// Check runs every check of x402-protocol.md §4 that needs no chain state: request shape, the payload
// paying the requirement exactly (x402.Match: amount, recipient, window with the 6 s margin), the token's
// EIP-712 domain, and the signature recovering to authorization.from. The mock's "chain" is Base Sepolia
// USDC only, so the domain is fixed. There is no balance or simulation step: the mock has no balances.
// Pure: now is a parameter (D-32).
func Check(req Request, now time.Time) (Checked, *Rejection) {
	p, r := req.PaymentPayload, req.PaymentRequirements
	if req.X402Version != x402.Version {
		return Checked{}, reject(ReasonInvalidVersion, fmt.Errorf("x402Version %d, want %d", req.X402Version, x402.Version))
	}
	if err := x402.CheckRequirements(r, evm.BaseSepoliaUSDC); err != nil {
		return Checked{}, reject(reasonFor(err, ReasonInvalidRequirements), err)
	}
	if err := x402.CheckPayload(p, evm.BaseSepoliaUSDC); err != nil {
		return Checked{}, reject(reasonFor(err, ReasonInvalidPayload), err)
	}
	// extra.name/version must equal the token's on-chain name()/version() (x402-protocol.md §4 step 5).
	domain := evm.BaseSepoliaUSDCDomain()
	if r.Extra.Name != domain.Name {
		return Checked{}, reject(ReasonTokenName, fmt.Errorf("extra.name %.32q, token is %q", r.Extra.Name, domain.Name))
	}
	if r.Extra.Version != domain.Version {
		return Checked{}, reject(ReasonTokenVersion, fmt.Errorf("extra.version %.32q, token is %q", r.Extra.Version, domain.Version))
	}
	if err := x402.Match(r, p, now); err != nil {
		return Checked{}, reject(reasonFor(err, ReasonInvalidRequirements), err)
	}
	auth, err := toEVM(p.Payload.Authorization)
	if err != nil {
		return Checked{}, reject(ReasonInvalidPayload, err)
	}
	if err := checkSignature(domain, auth, p.Payload.Signature); err != nil {
		reason := ReasonSignature
		if errors.Is(err, errHighS) {
			reason = ReasonNonCanonical
		}
		return Checked{}, reject(reason, err)
	}
	return Checked{Payer: auth.From, Nonce: auth.Nonce, Value: auth.Value}, nil
}

// errHighS marks a signature whose s is above n/2 (malleable; EIP-2).
var errHighS = errors.New("signature s is above secp256k1 n/2 (non-canonical)")

// secp256k1HalfN is n/2 of secp256k1; a canonical signature has s ≤ n/2.
var secp256k1HalfN = new(big.Int).Rsh(crypto.S256().Params().N, 1)

// checkSignature recovers the EIP-712 signer and compares it with authorization.from.
func checkSignature(d evm.Domain, a evm.Authorization, sigHex string) error {
	digest, err := evm.TypedDataHash(d, a)
	if err != nil {
		return err
	}
	sig, err := hex.DecodeString(strings.TrimPrefix(sigHex, "0x"))
	if err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	// The reference facilitator names a high-s signature separately (x402-protocol.md §4); evm.RecoverSigner
	// refuses it too, but with the generic error, so test s here first.
	if len(sig) == evm.SignatureLength && new(big.Int).SetBytes(sig[32:64]).Cmp(secp256k1HalfN) > 0 {
		return errHighS
	}
	signer, err := evm.RecoverSigner(digest, sig)
	if err != nil {
		return err
	}
	if signer != a.From {
		return fmt.Errorf("signature recovers to %s, not authorization.from %s", signer.Hex(), a.From.Hex())
	}
	return nil
}

// toEVM converts a wire authorization (already shape-checked by x402.CheckPayload) to the signed struct.
func toEVM(a x402.Authorization) (evm.Authorization, error) {
	n, err := hex.DecodeString(strings.TrimPrefix(a.Nonce, "0x"))
	if err != nil || len(n) != 32 {
		return evm.Authorization{}, fmt.Errorf("authorization.nonce must be 32 bytes of hex")
	}
	out := evm.Authorization{
		From:        common.HexToAddress(a.From),
		To:          common.HexToAddress(a.To),
		Value:       a.Value,
		ValidAfter:  int64(a.ValidAfter),
		ValidBefore: int64(a.ValidBefore),
	}
	copy(out.Nonce[:], n)
	return out, nil
}

// reasonFor maps x402 decode and match errors to facilitator reason codes; anything else gets def.
func reasonFor(err error, def string) string {
	switch {
	case errors.Is(err, x402.ErrVersion):
		return ReasonInvalidVersion
	case errors.Is(err, x402.ErrScheme):
		return ReasonUnsupportedScheme
	case errors.Is(err, x402.ErrNetwork), errors.Is(err, x402.ErrNetworkMismatch):
		return ReasonInvalidNetwork
	case errors.Is(err, x402.ErrSchemeMismatch):
		return ReasonInvalidScheme
	case errors.Is(err, x402.ErrRecipientMismatch):
		return ReasonRecipientMismatch
	case errors.Is(err, x402.ErrAmountMismatch):
		return ReasonValueMismatch
	case errors.Is(err, x402.ErrNotYetValid):
		return ReasonValidAfter
	// ErrWindowTooLong is a validBefore further out than maxTimeoutSeconds (+ skew) allows: still a
	// validBefore problem, and the reference has no separate code for it.
	case errors.Is(err, x402.ErrExpired), errors.Is(err, x402.ErrWindowTooLong):
		return ReasonValidBefore
	}
	return def
}
