package mockfac_test

import (
	"encoding/hex"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

func TestVerifyHappyPathRealSignature(t *testing.T) {
	r, _, _ := newTestRouter(t)
	key := testKey(t)
	var got mockfac.VerifyResponse
	if code := do(t, r, http.MethodPost, "/verify", signedRequest(t, key, 1, nil), &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	want := crypto.PubkeyToAddress(key.PublicKey).Hex()
	if !got.IsValid || got.InvalidReason != "" || got.Payer != want {
		t.Fatalf("verify = %+v, want valid with payer %s", got, want)
	}
}

// TestVerifyRejects proves each verification rule can fail (D-35), with the doc's reason code.
func TestVerifyRejects(t *testing.T) {
	key := testKey(t)
	other, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		req  func() mockfac.Request
		want string
	}{
		{"signed by another key", func() mockfac.Request {
			req := signedRequest(t, other, 1, nil)
			req.PaymentPayload.Payload.Authorization.From = crypto.PubkeyToAddress(key.PublicKey).Hex()
			return req
		}, mockfac.ReasonSignature},
		{"terms changed after signing", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentPayload.Payload.Authorization.ValidBefore--
			return req
		}, mockfac.ReasonSignature},
		{"garbage signature (r out of range)", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentPayload.Payload.Signature = "0x" + strings.Repeat("ff", 32) + strings.Repeat("00", 31) + "011b"
			return req
		}, mockfac.ReasonSignature},
		{"high-s twin of a valid signature", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentPayload.Payload.Signature = highSTwin(t, req.PaymentPayload.Payload.Signature)
			return req
		}, mockfac.ReasonNonCanonical},
		{"value below price", func() mockfac.Request {
			return signedRequest(t, key, 1, func(a *x402.Authorization) { a.Value = testAmount - 1 })
		}, mockfac.ReasonValueMismatch},
		{"value above price", func() mockfac.Request {
			return signedRequest(t, key, 1, func(a *x402.Authorization) { a.Value = testAmount + 1 })
		}, mockfac.ReasonValueMismatch},
		{"wrong recipient", func() mockfac.Request {
			return signedRequest(t, key, 1, func(a *x402.Authorization) { a.To = x402.USDCBaseSepolia })
		}, mockfac.ReasonRecipientMismatch},
		{"expired", func() mockfac.Request {
			return signedRequest(t, key, 1, func(a *x402.Authorization) { a.ValidBefore = x402.TimestampOf(testNow.Add(-time.Second)) })
		}, mockfac.ReasonValidBefore},
		{"under the 6 s margin", func() mockfac.Request {
			return signedRequest(t, key, 1, func(a *x402.Authorization) { a.ValidBefore = x402.TimestampOf(testNow.Add(5 * time.Second)) })
		}, mockfac.ReasonValidBefore},
		{"not yet valid", func() mockfac.Request {
			return signedRequest(t, key, 1, func(a *x402.Authorization) { a.ValidAfter = x402.TimestampOf(testNow.Add(time.Minute)) })
		}, mockfac.ReasonValidAfter},
		{"x402Version 1", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.X402Version = 1
			return req
		}, mockfac.ReasonInvalidVersion},
		{"payload version 1", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentPayload.X402Version = 1
			return req
		}, mockfac.ReasonInvalidVersion},
		{"mainnet domain name", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentRequirements.Extra.Name = "USD Coin"
			req.PaymentPayload.Accepted.Extra.Name = "USD Coin"
			return req
		}, mockfac.ReasonTokenName},
		{"domain version", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentRequirements.Extra.Version = "1"
			req.PaymentPayload.Accepted.Extra.Version = "1"
			return req
		}, mockfac.ReasonTokenVersion},
		{"other network", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentRequirements.Network = "eip155:8453"
			return req
		}, mockfac.ReasonInvalidNetwork},
		{"accepted differs from requirement", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentPayload.Accepted.MaxTimeoutSeconds = 120
			return req
		}, mockfac.ReasonInvalidRequirements},
		{"malformed nonce", func() mockfac.Request {
			req := signedRequest(t, key, 1, nil)
			req.PaymentPayload.Payload.Authorization.Nonce = "0x1234"
			return req
		}, mockfac.ReasonInvalidPayload},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, _, _ := newTestRouter(t)
			var got mockfac.VerifyResponse
			if code := do(t, r, http.MethodPost, "/verify", tc.req(), &got); code != http.StatusOK {
				t.Fatalf("status %d", code)
			}
			if got.IsValid || got.InvalidReason != tc.want {
				t.Fatalf("verify = %+v, want invalid %q", got, tc.want)
			}
		})
	}
}

func TestVerifyMalformedBodyIs400(t *testing.T) {
	r, _, _ := newTestRouter(t)
	for _, body := range [][]byte{[]byte("{"), []byte(`{"paymentPayload":{"payload":{"authorization":{"value":"1.5"}}}}`),
		[]byte(`{"x402Version":2}{"x402Version":2}`),
		// x402.DecodeJSON (shared with the facilitator client): ambiguous keys are a parser differential.
		[]byte(`{"x402Version":2,"x402Version":2}`),
		[]byte(`{"x402Version":2,"X402Version":2}`),
		[]byte(`{"x402Version":2,"paymentPayload":{"payload":{"authorization":{"value":"1","VALUE":"10000"}}}}`),
	} {
		var got mockfac.VerifyResponse
		if code := do(t, r, http.MethodPost, "/verify", body, &got); code != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", body, code)
		}
		if got.IsValid || got.InvalidReason != mockfac.ReasonInvalidPayload {
			t.Fatalf("%s: verify = %+v", body, got)
		}
	}
}

func TestSupportedShape(t *testing.T) {
	r, _, _ := newTestRouter(t)
	var got map[string]any
	if code := do(t, r, http.MethodGet, "/supported", nil, &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	kinds, ok := got["kinds"].([]any)
	if !ok || len(kinds) != 1 {
		t.Fatalf("kinds = %v", got["kinds"])
	}
	k := kinds[0].(map[string]any)
	if k["x402Version"] != float64(2) || k["scheme"] != "exact" || k["network"] != "eip155:84532" {
		t.Fatalf("kind = %v", k)
	}
	if _, ok := got["extensions"].([]any); !ok {
		t.Fatalf("extensions = %v, want an array", got["extensions"])
	}
	signers, ok := got["signers"].(map[string]any)["eip155:*"].([]any)
	if !ok || len(signers) != 1 {
		t.Fatalf("signers = %v", got["signers"])
	}
}

func TestHealthEndpoints(t *testing.T) {
	r, _, _ := newTestRouter(t)
	for _, p := range []string{"/livez", "/readyz"} {
		if code := do(t, r, http.MethodGet, p, nil, nil); code != http.StatusOK {
			t.Fatalf("%s: status %d", p, code)
		}
	}
}

// highSTwin returns the malleable twin of a low-s signature: s' = n - s with v flipped between 27 and 28.
// It recovers to the same address, so only the canonical-s check can refuse it.
func highSTwin(t *testing.T, sigHex string) string {
	t.Helper()
	sig := common.FromHex(sigHex)
	s := new(big.Int).Sub(crypto.S256().Params().N, new(big.Int).SetBytes(sig[32:64]))
	s.FillBytes(sig[32:64])
	sig[64] = 55 - sig[64]
	return "0x" + hex.EncodeToString(sig)
}
