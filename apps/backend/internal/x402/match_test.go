package x402

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

// TestMatch has one row per way a payload can fail to pay the requirement (D-35), plus the happy path.
func TestMatch(t *testing.T) {
	// The fixture authorization is valid for [1740672089, 1740672154).
	now := time.Unix(1740672100, 0)
	other := "0x0000000000000000000000000000000000000001"

	tests := []struct {
		name   string
		mutate func(p *PaymentPayload)
		now    time.Time
		want   error
	}{
		{"happy path", func(*PaymentPayload) {}, now, nil},
		{"addresses differ only in case", func(p *PaymentPayload) {
			p.Accepted.Asset = strings.ToLower(p.Accepted.Asset)
			p.Accepted.PayTo = strings.ToLower(p.Accepted.PayTo)
			p.Payload.Authorization.To = "0x" + strings.ToUpper(fixturePayTo[2:])
		}, now, nil},
		{"validAfter == now", func(*PaymentPayload) {}, time.Unix(1740672089, 0), nil},
		{"exactly MinValidity left", func(*PaymentPayload) {}, time.Unix(1740672154-6, 0), nil},

		{"scheme", func(p *PaymentPayload) { p.Accepted.Scheme = "upto" }, now, ErrSchemeMismatch},
		{"network", func(p *PaymentPayload) { p.Accepted.Network = "eip155:8453" }, now, ErrNetworkMismatch},
		{"asset", func(p *PaymentPayload) { p.Accepted.Asset = other }, now, ErrAssetMismatch},
		{"extra.name", func(p *PaymentPayload) { p.Accepted.Extra.Name = "USD Coin" }, now, ErrDomainMismatch},
		{"extra.version", func(p *PaymentPayload) { p.Accepted.Extra.Version = "1" }, now, ErrDomainMismatch},
		{"accepted payTo", func(p *PaymentPayload) { p.Accepted.PayTo = other }, now, ErrRecipientMismatch},
		{"authorization.to", func(p *PaymentPayload) { p.Payload.Authorization.To = other }, now, ErrRecipientMismatch},
		{"accepted amount lower", func(p *PaymentPayload) { p.Accepted.Amount = 9999 }, now, ErrAmountMismatch},
		{"value lower", func(p *PaymentPayload) { p.Payload.Authorization.Value = 9999 }, now, ErrAmountMismatch},
		{"value higher", func(p *PaymentPayload) { p.Payload.Authorization.Value = 10001 }, now, ErrAmountMismatch},
		{"accepted extra has an extra key", func(p *PaymentPayload) {
			p.Accepted.Extra.Unknown = map[string]json.RawMessage{"feePayer": json.RawMessage(`"0x01"`)}
		}, now, ErrExtraMismatch},
		{"accepted extra.paymentFlow", func(p *PaymentPayload) { p.Accepted.Extra.PaymentFlow = "upfront" }, now, ErrExtraMismatch},
		{"accepted maxTimeoutSeconds", func(p *PaymentPayload) { p.Accepted.MaxTimeoutSeconds = 3600 }, now, ErrTimeoutMismatch},
		{"window at maxTimeout + skew", func(p *PaymentPayload) { p.Payload.Authorization.ValidBefore = 1740672100 + 65 }, now, nil},
		{"window past maxTimeout + skew", func(p *PaymentPayload) { p.Payload.Authorization.ValidBefore = 1740672100 + 66 }, now, ErrWindowTooLong},
		{"window of a day", func(p *PaymentPayload) { p.Payload.Authorization.ValidBefore = 1740672100 + 86400 }, now, ErrWindowTooLong},
		{"before validAfter", func(*PaymentPayload) {}, time.Unix(1740672088, 0), ErrNotYetValid},
		{"less than MinValidity left", func(*PaymentPayload) {}, time.Unix(1740672154-5, 0), ErrExpired},
		{"at validBefore", func(*PaymentPayload) {}, time.Unix(1740672154, 0), ErrExpired},
		{"after validBefore", func(*PaymentPayload) {}, time.Unix(1740672154+3600, 0), ErrExpired},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := fixturePayload()
			tc.mutate(&p)
			err := Match(fixtureRequirements(), p, tc.now)
			if tc.want == nil && err != nil {
				t.Fatalf("Match: %v", err)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Match err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestMatchHugeMaxTimeout: the window cap cannot overflow on an absurd maxTimeoutSeconds.
func TestMatchHugeMaxTimeout(t *testing.T) {
	req := fixtureRequirements()
	req.MaxTimeoutSeconds = math.MaxInt64
	p := fixturePayload()
	p.Accepted.MaxTimeoutSeconds = math.MaxInt64
	if err := Match(req, p, time.Unix(1740672100, 0)); err != nil {
		t.Fatalf("Match: %v", err)
	}
}

// TestMatchSubSecondNow: the window is in whole seconds, as the contract compares block.timestamp.
func TestMatchSubSecondNow(t *testing.T) {
	now := time.Unix(1740672154-6, 999_999_999)
	if err := Match(fixtureRequirements(), fixturePayload(), now); err != nil {
		t.Fatalf("Match: %v", err)
	}
}
