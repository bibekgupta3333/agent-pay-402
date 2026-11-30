package facilitator

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// Fixtures from the worked Base Sepolia example of x402-protocol.md §3.4.
const (
	fixturePayer = "0x857b06519E91e3A54538791bDbb0E22373e36b66"
	fixturePayTo = "0x209693Bc6afc0C5328bA36FaF03C514EF312287C"
	fixtureSig   = "0x2d6a7588d6acca505cbf0d9a4a227e0c52c6c34008c8e8986a1283259764173608a2ce6496642e377d6da8dbbf5836e9bd15092f9ecab05ded3d6293af148b571c"
	fixtureNonce = "0xf3746613c2d920b5fdabc0856f2aeb2d4f88ee6037b8cc5d04a71a4462f13480"
	fixtureTx    = "0x1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
)

// testTimeout is the per-call deadline in tests: short, so slow-server cases finish fast.
const testTimeout = 100 * time.Millisecond

func fixtureRequirements() x402.PaymentRequirements {
	return x402.PaymentRequirements{
		Scheme: x402.SchemeExact, Network: x402.NetworkBaseSepolia, Amount: 10000, Asset: x402.USDCBaseSepolia,
		PayTo: fixturePayTo, MaxTimeoutSeconds: 60, Extra: x402.Extra{Name: "USDC", Version: "2"},
	}
}

func fixturePayload() x402.PaymentPayload {
	return x402.PaymentPayload{
		X402Version: x402.Version,
		Accepted:    fixtureRequirements(),
		Payload: x402.ExactPayload{
			Signature: fixtureSig,
			Authorization: x402.Authorization{
				From: fixturePayer, To: fixturePayTo, Value: 10000,
				ValidAfter: 0, ValidBefore: 1740672154, Nonce: fixtureNonce,
			},
		},
	}
}

// newClient starts h behind httptest and returns a client for it with short deadlines.
func newClient(t *testing.T, h http.HandlerFunc, opts HTTPClientOptions) *HTTPClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return newClientFor(t, srv.URL, opts)
}

func newClientFor(t *testing.T, base string, opts HTTPClientOptions) *HTTPClient {
	t.Helper()
	if opts.VerifyTimeout == 0 {
		opts.VerifyTimeout = testTimeout
	}
	if opts.SettleTimeout == 0 {
		opts.SettleTimeout = testTimeout
	}
	if opts.SupportedTimeout == 0 {
		opts.SupportedTimeout = testTimeout
	}
	c, err := NewHTTPClient(base, opts)
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	return c
}

// reply answers every request with status and body.
func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// hang reads the request and never answers; it returns when the client gives up. The body must
// be drained: only then does the server watch the connection and cancel r.Context on close.
func hang(_ http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	<-r.Context().Done()
}

// oversized answers 200 with a valid-looking body larger than MaxResponseBytes.
func oversized(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, `{"isValid":true,"pad":"`+strings.Repeat("a", MaxResponseBytes)+`"}`)
}

// closedURL returns the URL of a server that is no longer listening: connecting fails.
func closedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

// decodeRequest reads a /verify or /settle body the way a facilitator would.
func decodeRequest(t *testing.T, r *http.Request) Request {
	t.Helper()
	var req Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Errorf("decode request: %v", err)
	}
	return req
}

// wantErr checks err against every target in want and none in notWant.
func wantErr(t *testing.T, err error, want []error, notWant ...error) {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want %v", want)
	}
	for _, w := range want {
		if !errors.Is(err, w) {
			t.Errorf("err = %v, want it to match %v", err, w)
		}
	}
	for _, n := range notWant {
		if errors.Is(err, n) {
			t.Errorf("err = %v, must not match %v", err, n)
		}
	}
	if strings.Contains(err.Error(), fixtureSig) {
		t.Errorf("error text contains the full signature: %v", err)
	}
}
