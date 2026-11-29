package x402

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
)

// MinValidity is the least time an authorization must have left before validBefore. The reference
// facilitator rejects anything closer than 6 s (x402-protocol.md §4, verification step 4).
const MinValidity = 6 * time.Second

// MaxClockSkew is how far past now + maxTimeoutSeconds we let validBefore reach, for clock skew
// between buyer and seller.
const MaxClockSkew = 5 * time.Second

// Match errors: the payload does not pay the requirement. Callers match them with errors.Is.
var (
	ErrSchemeMismatch    = errors.New("x402: scheme mismatch")
	ErrNetworkMismatch   = errors.New("x402: network mismatch")
	ErrAssetMismatch     = errors.New("x402: asset mismatch")
	ErrRecipientMismatch = errors.New("x402: payTo mismatch")
	ErrAmountMismatch    = errors.New("x402: amount mismatch")
	ErrDomainMismatch    = errors.New("x402: EIP-712 domain mismatch")
	ErrExtraMismatch     = errors.New("x402: extra mismatch")
	ErrTimeoutMismatch   = errors.New("x402: maxTimeoutSeconds mismatch")
	ErrWindowTooLong     = errors.New("x402: authorization window too long")
	ErrNotYetValid       = errors.New("x402: authorization not yet valid")
	ErrExpired           = errors.New("x402: authorization expired or expiring")
)

// Match reports whether payload p pays requirement req at time now (x402-protocol.md §4, EXACT-EVM
// Phase 2): the echoed requirement and the signed authorization must agree with req on scheme,
// network, asset, maxTimeoutSeconds, the whole extra, recipient and the exact amount, and the
// authorization must satisfy validAfter ≤ now, validBefore − now ≥ MinValidity and
// validBefore ≤ now + maxTimeoutSeconds + MaxClockSkew. Addresses compare case-insensitively
// (x402-protocol.md §9 q2). The signature itself is checked elsewhere. Pure: now is a parameter (D-32).
func Match(req PaymentRequirements, p PaymentPayload, now time.Time) error {
	acc, auth := p.Accepted, p.Payload.Authorization
	switch {
	case acc.Scheme != req.Scheme:
		return fmt.Errorf("%w: %.32q, want %.32q", ErrSchemeMismatch, acc.Scheme, req.Scheme)
	case acc.Network != req.Network:
		return fmt.Errorf("%w: %.32q, want %.32q", ErrNetworkMismatch, acc.Network, req.Network)
	case !strings.EqualFold(acc.Asset, req.Asset):
		return fmt.Errorf("%w: %.64q, want %.64q", ErrAssetMismatch, acc.Asset, req.Asset)
	case acc.Extra.Name != req.Extra.Name || acc.Extra.Version != req.Extra.Version:
		return fmt.Errorf("%w: %.32q/%.32q, want %.32q/%.32q", ErrDomainMismatch,
			acc.Extra.Name, acc.Extra.Version, req.Extra.Name, req.Extra.Version)
	case !sameExtra(acc.Extra, req.Extra):
		return fmt.Errorf("%w: accepted.extra differs from the requirement", ErrExtraMismatch)
	case acc.MaxTimeoutSeconds != req.MaxTimeoutSeconds:
		return fmt.Errorf("%w: %d, want %d", ErrTimeoutMismatch, acc.MaxTimeoutSeconds, req.MaxTimeoutSeconds)
	case !strings.EqualFold(acc.PayTo, req.PayTo):
		return fmt.Errorf("%w: accepted %.64q, want %.64q", ErrRecipientMismatch, acc.PayTo, req.PayTo)
	case !strings.EqualFold(auth.To, req.PayTo):
		return fmt.Errorf("%w: authorization.to %.64q, want %.64q", ErrRecipientMismatch, auth.To, req.PayTo)
	// The exact scheme pays exactly the price: no more, no less (x402-protocol.md §4 step 3).
	case acc.Amount != req.Amount:
		return fmt.Errorf("%w: accepted %s, want %s", ErrAmountMismatch, acc.Amount, req.Amount)
	case auth.Value != req.Amount:
		return fmt.Errorf("%w: authorization.value %s, want %s", ErrAmountMismatch, auth.Value, req.Amount)
	}
	return checkWindow(auth, req.MaxTimeoutSeconds, now)
}

// sameExtra compares every key of two extras; unknown values are compacted on decode.
func sameExtra(a, b Extra) bool {
	return a.Name == b.Name && a.Version == b.Version &&
		a.AssetTransferMethod == b.AssetTransferMethod && a.PaymentFlow == b.PaymentFlow &&
		maps.EqualFunc(a.Unknown, b.Unknown, func(x, y json.RawMessage) bool { return bytes.Equal(x, y) })
}

// checkWindow enforces validAfter ≤ now, validBefore − now ≥ MinValidity and
// validBefore − now ≤ maxTimeout + MaxClockSkew, in whole Unix seconds as the contract sees them.
func checkWindow(auth Authorization, maxTimeout int64, now time.Time) error {
	n := TimestampOf(now)
	if auth.ValidAfter > n {
		return fmt.Errorf("%w: validAfter %s > now %s", ErrNotYetValid, auth.ValidAfter, n)
	}
	// Subtract in int64 seconds: both are ≤ 18 digits, so this cannot overflow.
	left := int64(auth.ValidBefore) - int64(n)
	if left < int64(MinValidity/time.Second) {
		return fmt.Errorf("%w: validBefore %s leaves %ds, need %s", ErrExpired, auth.ValidBefore, left, MinValidity)
	}
	// D-19: a long window keeps an UNKNOWN outcome open longer. Subtract rather than add so a huge
	// maxTimeout cannot overflow.
	if left-int64(MaxClockSkew/time.Second) > maxTimeout {
		return fmt.Errorf("%w: validBefore %s is %ds away, max %ds + %s", ErrWindowTooLong, auth.ValidBefore, left, maxTimeout, MaxClockSkew)
	}
	return nil
}
