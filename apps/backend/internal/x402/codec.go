package x402

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// MaxHeaderBytes caps an encoded header before it is decoded (x402-protocol.md §10: about 64 KiB).
const MaxHeaderBytes = 64 << 10

// Decode errors. Callers match them with errors.Is; httpapi maps them to problem+json (D-33).
var (
	ErrHeaderTooLarge = errors.New("x402: header too large")
	ErrMalformed      = errors.New("x402: malformed header")
	ErrVersion        = errors.New("x402: unsupported x402Version")
	ErrScheme         = errors.New("x402: unsupported scheme")
	ErrNetwork        = errors.New("x402: unsupported network")
	ErrAsset          = errors.New("x402: unexpected asset")
	ErrInvalid        = errors.New("x402: invalid field")
	// ErrNoSupportedRequirement: no accepts entry is exact on eip155:84532 for the expected asset.
	ErrNoSupportedRequirement = errors.New("x402: no supported payment requirement")
)

// EncodeRequired returns the PAYMENT-REQUIRED header value for r.
func EncodeRequired(r PaymentRequired) (string, error) { return encode(r) }

// EncodePayload returns the PAYMENT-SIGNATURE header value for p.
func EncodePayload(p PaymentPayload) (string, error) { return encode(p) }

// EncodeSettlement returns the PAYMENT-RESPONSE header value for s.
func EncodeSettlement(s SettlementResponse) (string, error) { return encode(s) }

// DecodeRequired parses a PAYMENT-REQUIRED header and keeps only the accepts entries we can pay:
// exact on eip155:84532 for expectedAsset (compared case-insensitively), D-03/D-06. A seller may
// also offer other networks or schemes; those entries are dropped, in the seller's order. If none
// is left it fails with ErrNoSupportedRequirement, wrapping the first entry's reason.
func DecodeRequired(header, expectedAsset string) (PaymentRequired, error) {
	var r PaymentRequired
	if err := decode(header, &r); err != nil {
		return PaymentRequired{}, err
	}
	r, err := checkRequired(r, expectedAsset)
	if err != nil {
		return PaymentRequired{}, fmt.Errorf("decode %s: %w", HeaderPaymentRequired, err)
	}
	return r, nil
}

// DecodePayload parses a PAYMENT-SIGNATURE header: version 2, an accepted requirement that is exact
// on eip155:84532 for expectedAsset, and a well-formed EIP-3009 authorization. Whether the payload
// pays the seller's requirement is Match's job.
func DecodePayload(header, expectedAsset string) (PaymentPayload, error) {
	var p PaymentPayload
	if err := decode(header, &p); err != nil {
		return PaymentPayload{}, err
	}
	if err := checkPayload(p, expectedAsset); err != nil {
		return PaymentPayload{}, fmt.Errorf("decode %s: %w", HeaderPaymentSignature, err)
	}
	return p, nil
}

// DecodeSettlement parses a PAYMENT-RESPONSE header. The network must be eip155:84532, and a
// success or settlement_pending response must carry a transaction hash (x402-protocol.md §3.3).
func DecodeSettlement(header string) (SettlementResponse, error) {
	body, err := decodeHeader(header)
	if err != nil {
		return SettlementResponse{}, err
	}
	s, err := parseSettlement(body)
	if err != nil {
		return SettlementResponse{}, fmt.Errorf("decode %s: %w", HeaderPaymentResponse, err)
	}
	return s, nil
}

// CheckRequirements applies DecodeRequired's per-entry checks to a requirement that arrived as JSON
// rather than in a header, such as the paymentRequirements of a facilitator /verify body (x402-protocol.md §5).
func CheckRequirements(r PaymentRequirements, expectedAsset string) error {
	return checkRequirements(r, expectedAsset)
}

// CheckPayload applies DecodePayload's checks to a payload that arrived as JSON rather than in a header,
// such as the paymentPayload of a facilitator /verify body (x402-protocol.md §5).
func CheckPayload(p PaymentPayload, expectedAsset string) error {
	return checkPayload(p, expectedAsset)
}

// ParseSettlement parses a facilitator /settle response body (plain JSON, not base64) with the
// checks of DecodeSettlement, so a body the gateway will echo in PAYMENT-RESPONSE is valid there.
func ParseSettlement(body []byte) (SettlementResponse, error) {
	s, err := parseSettlement(body)
	if err != nil {
		return SettlementResponse{}, fmt.Errorf("parse settlement: %w", err)
	}
	return s, nil
}

// settlementWire distinguishes missing or null required fields from explicit false and "".
type settlementWire struct {
	Success      *bool                      `json:"success"`
	ErrorReason  string                     `json:"errorReason"`
	ErrorMessage string                     `json:"errorMessage"`
	Payer        string                     `json:"payer"`
	Transaction  *string                    `json:"transaction"`
	Network      string                     `json:"network"`
	Amount       *money.Amount              `json:"amount"`
	Extensions   map[string]json.RawMessage `json:"extensions"`
}

func parseSettlement(body []byte) (SettlementResponse, error) {
	var w settlementWire
	if err := DecodeJSON(body, &w); err != nil {
		return SettlementResponse{}, err
	}
	switch {
	case w.Success == nil:
		return SettlementResponse{}, fmt.Errorf("%w: success must be a boolean", ErrInvalid)
	case w.Transaction == nil:
		return SettlementResponse{}, fmt.Errorf("%w: transaction must be a string", ErrInvalid)
	case *w.Success && w.ErrorReason != "":
		return SettlementResponse{}, fmt.Errorf("%w: success cannot carry an errorReason", ErrInvalid)
	}
	s := SettlementResponse{
		Success:      *w.Success,
		ErrorReason:  w.ErrorReason,
		ErrorMessage: w.ErrorMessage,
		Payer:        w.Payer,
		Transaction:  *w.Transaction,
		Network:      w.Network,
		Amount:       w.Amount,
		Extensions:   w.Extensions,
	}
	if err := checkSettlement(s); err != nil {
		return SettlementResponse{}, err
	}
	return s, nil
}

// encode is JSON, then standard base64 with padding, as the reference implementation does
// (x402-protocol.md §2).
func encode(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("x402: encode: %w", err)
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// decodings are tried in order: standard first (what the spec and reference send), then the
// unpadded and URL-safe forms we tolerate (x402-protocol.md §2, our choice).
var decodings = [...]*base64.Encoding{
	base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
}

// decode reverses encode into v, bounded by MaxHeaderBytes.
func decode(header string, v any) error {
	raw, err := decodeHeader(header)
	if err != nil {
		return err
	}
	return DecodeJSON(raw, v)
}

func decodeHeader(header string) ([]byte, error) {
	if len(header) > MaxHeaderBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrHeaderTooLarge, len(header))
	}
	var raw []byte
	err := errors.New("empty header")
	for _, enc := range decodings {
		if raw, err = enc.DecodeString(header); err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: base64: %v", ErrMalformed, err)
	}
	return raw, nil
}

// DecodeJSON parses one JSON document into v (a pointer) with the rules the header decoders use:
// repeated keys, keys that differ from a declared field only by case, and trailing data are
// ErrMalformed (trailing data also matches ErrTrailingData; encoding/json errors stay reachable
// with errors.As). It is the one strict JSON path: facilitator responses (internal/facilitator)
// and the mock facilitator's request bodies (internal/mockfac) go through it too.
func DecodeJSON(raw []byte, v any) error {
	// Reject repeated and case-variant keys before encoding/json resolves them its own way.
	if err := checkKeys(raw, reflect.TypeOf(v).Elem()); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: json: %w", ErrMalformed, err)
	}
	return nil
}

// checkRequired validates r and returns it with only the supported accepts entries.
func checkRequired(r PaymentRequired, expectedAsset string) (PaymentRequired, error) {
	if r.X402Version != Version {
		return r, fmt.Errorf("%w: %d", ErrVersion, r.X402Version)
	}
	if r.Resource.URL == "" {
		return r, fmt.Errorf("%w: resource.url is empty", ErrInvalid)
	}
	if len(r.Accepts) == 0 {
		return r, fmt.Errorf("%w: accepts is empty", ErrInvalid)
	}
	var kept []PaymentRequirements
	var first error
	for i, req := range r.Accepts {
		if err := checkRequirements(req, expectedAsset); err != nil {
			if first == nil {
				first = fmt.Errorf("accepts[%d]: %w", i, err)
			}
			continue
		}
		kept = append(kept, req)
	}
	if len(kept) == 0 {
		return r, fmt.Errorf("%w: %w", ErrNoSupportedRequirement, first)
	}
	r.Accepts = kept
	return r, nil
}

// checkRequirements enforces D-03/D-06 and the shape of the signing allowlist of x402-protocol.md §10.
// It checks that extra.name/version are present, not their values: pinning the EIP-712 domain to
// name "USDC", version "2" is the signer's job (D-21), so a 402 naming another domain still decodes
// and is refused where we would sign it.
func checkRequirements(r PaymentRequirements, expectedAsset string) error {
	switch {
	case r.Scheme != SchemeExact:
		return fmt.Errorf("%w: %.32q", ErrScheme, r.Scheme)
	case r.Network != NetworkBaseSepolia:
		return fmt.Errorf("%w: %.32q", ErrNetwork, r.Network)
	case expectedAsset == "" || !strings.EqualFold(r.Asset, expectedAsset):
		return fmt.Errorf("%w: %.64q", ErrAsset, r.Asset)
	case !r.Amount.IsPositive():
		return fmt.Errorf("%w: amount %s is not positive", ErrInvalid, r.Amount)
	case !isAddress(r.PayTo):
		return fmt.Errorf("%w: payTo %.64q", ErrInvalid, r.PayTo)
	case r.MaxTimeoutSeconds <= 0:
		return fmt.Errorf("%w: maxTimeoutSeconds %d", ErrInvalid, r.MaxTimeoutSeconds)
	// extra.name/version are the EIP-712 domain, which exact on EVM with EIP-3009 requires
	// (EXACT-EVM §1). Another scheme or transfer method would not need them.
	case r.Extra.Name == "" || r.Extra.Version == "":
		return fmt.Errorf("%w: extra.name and extra.version are required", ErrInvalid)
	case r.Extra.AssetTransferMethod != "" && r.Extra.AssetTransferMethod != "eip3009":
		return fmt.Errorf("%w: extra.assetTransferMethod %.32q", ErrInvalid, r.Extra.AssetTransferMethod)
	case r.Extra.PaymentFlow != "" && r.Extra.PaymentFlow != "authorization":
		return fmt.Errorf("%w: extra.paymentFlow %.32q", ErrInvalid, r.Extra.PaymentFlow)
	}
	return nil
}

func checkPayload(p PaymentPayload, expectedAsset string) error {
	if p.X402Version != Version {
		return fmt.Errorf("%w: %d", ErrVersion, p.X402Version)
	}
	if err := checkRequirements(p.Accepted, expectedAsset); err != nil {
		return fmt.Errorf("accepted: %w", err)
	}
	a := p.Payload.Authorization
	switch {
	case !isHex(p.Payload.Signature, 65):
		return fmt.Errorf("%w: signature must be 0x + 130 hex", ErrInvalid)
	case !isAddress(a.From):
		return fmt.Errorf("%w: authorization.from %.64q", ErrInvalid, a.From)
	case !isAddress(a.To):
		return fmt.Errorf("%w: authorization.to %.64q", ErrInvalid, a.To)
	case !a.Value.IsPositive():
		return fmt.Errorf("%w: authorization.value %s is not positive", ErrInvalid, a.Value)
	case !isHex(a.Nonce, 32):
		return fmt.Errorf("%w: authorization.nonce must be 0x + 64 hex", ErrInvalid)
	}
	return nil
}

func checkSettlement(s SettlementResponse) error {
	switch {
	case s.Network != NetworkBaseSepolia:
		return fmt.Errorf("%w: %.32q", ErrNetwork, s.Network)
	case (s.Transaction != "" || s.Success || s.ErrorReason == ReasonSettlementPending) && !isHex(s.Transaction, 32):
		return fmt.Errorf("%w: transaction must be 0x + 64 hex", ErrInvalid)
	case s.Payer != "" && !isAddress(s.Payer):
		return fmt.Errorf("%w: payer %.64q", ErrInvalid, s.Payer)
	case s.Amount != nil && !s.Amount.IsPositive():
		return fmt.Errorf("%w: amount %s is not positive", ErrInvalid, s.Amount)
	}
	return nil
}

// isAddress reports whether s is an EVM address: "0x" + 40 hex digits, any case.
func isAddress(s string) bool { return isHex(s, 20) }

// isHex reports whether s is "0x" followed by exactly 2*n hex digits of either case.
func isHex(s string, n int) bool {
	h, ok := strings.CutPrefix(s, "0x")
	if !ok || len(h) != 2*n {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}
