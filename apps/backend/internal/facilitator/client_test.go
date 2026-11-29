package facilitator

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

func TestFacilitatorClient(t *testing.T) {
	ctx := context.Background()

	t.Run("verify valid", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/facilitator/verify" {
				t.Errorf("got %s %s, want POST /facilitator/verify", r.Method, r.URL.Path)
			}
			if ct := r.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q", ct)
			}
			req := decodeRequest(t, r)
			if req.X402Version != 2 || req.PaymentPayload.Payload.Signature != fixtureSig ||
				req.PaymentRequirements.PayTo != fixturePayTo {
				t.Errorf("request body = %+v", req)
			}
			reply(200, `{"isValid":true,"payer":"`+strings.ToLower(fixturePayer)+`"}`)(w, r)
		}, HTTPClientOptions{})
		c.base += "/facilitator"
		res, err := c.Verify(ctx, fixturePayload(), fixtureRequirements())
		if err != nil || !res.IsValid || !strings.EqualFold(res.Payer, fixturePayer) {
			t.Fatalf("Verify = %+v, %v", res, err)
		}
	})

	t.Run("verify invalid is a value", func(t *testing.T) {
		for _, status := range []int{200, 400} {
			c := newClient(t, reply(status, `{"isValid":false,"invalidReason":"insufficient_funds","payer":"`+fixturePayer+`"}`), HTTPClientOptions{})
			res, err := c.Verify(ctx, fixturePayload(), fixtureRequirements())
			if err != nil || res.IsValid || res.InvalidReason != "insufficient_funds" {
				t.Fatalf("HTTP %d: Verify = %+v, %v", status, res, err)
			}
		}
	})

	t.Run("verify 5xx and 429 are unavailable", func(t *testing.T) {
		for _, status := range []int{500, 502, 503, 429} {
			c := newClient(t, reply(status, `{"isValid":false}`), HTTPClientOptions{})
			_, err := c.Verify(ctx, fixturePayload(), fixtureRequirements())
			wantErr(t, err, []error{ErrUnavailable}, ErrOutcomeUnknown, ErrTimeout)
		}
	})

	t.Run("verify slow server times out as unavailable", func(t *testing.T) {
		c := newClient(t, hang, HTTPClientOptions{})
		_, err := c.Verify(ctx, fixturePayload(), fixtureRequirements())
		wantErr(t, err, []error{ErrUnavailable, ErrTimeout}, ErrOutcomeUnknown)
	})

	t.Run("verify with a done context is unavailable and canceled", func(t *testing.T) {
		c := newClient(t, reply(200, `{"isValid":true}`), HTTPClientOptions{})
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := c.Verify(cctx, fixturePayload(), fixtureRequirements())
		wantErr(t, err, []error{ErrUnavailable, ErrCanceled}, ErrOutcomeUnknown)
	})

	t.Run("verify connection refused is unavailable", func(t *testing.T) {
		c := newClientFor(t, closedURL(t), HTTPClientOptions{})
		_, err := c.Verify(ctx, fixturePayload(), fixtureRequirements())
		wantErr(t, err, []error{ErrUnavailable}, ErrOutcomeUnknown, ErrTimeout)
	})

	t.Run("verify bad responses", func(t *testing.T) {
		tests := map[string]http.HandlerFunc{
			"oversized body":      oversized,
			"malformed json":      reply(200, `{"isValid":tru`),
			"html":                reply(200, `<html>ok</html>`),
			"isValid missing":     reply(200, `{"payer":"`+fixturePayer+`"}`),
			"isValid as string":   reply(200, `{"isValid":"true"}`),
			"case-variant key":    reply(200, `{"isValid":false,"IsValid":true}`),
			"repeated key":        reply(200, `{"isValid":false,"isValid":true}`),
			"valid on 4xx":        reply(400, `{"isValid":true}`),
			"other payer":         reply(200, `{"isValid":true,"payer":"`+fixturePayTo+`"}`),
			"redirect":            http.RedirectHandler("https://example.com/verify", http.StatusTemporaryRedirect).ServeHTTP,
			"404 html":            reply(404, `<html>not found</html>`),
			"trailing document":   reply(200, `{"isValid":true} {"isValid":false}`),
			"empty 200":           reply(200, ``),
			"array not an object": reply(200, `[]`),
		}
		for name, h := range tests {
			t.Run(name, func(t *testing.T) {
				c := newClient(t, h, HTTPClientOptions{})
				_, err := c.Verify(ctx, fixturePayload(), fixtureRequirements())
				wantErr(t, err, []error{ErrBadResponse}, ErrUnavailable, ErrOutcomeUnknown)
			})
		}
	})

	t.Run("supported lists exact on Base Sepolia", func(t *testing.T) {
		body, err := os.ReadFile("testdata/supported_x402org.json")
		if err != nil {
			t.Fatal(err)
		}
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/supported" {
				t.Errorf("got %s %s, want GET /supported", r.Method, r.URL.Path)
			}
			reply(200, string(body))(w, r)
		}, HTTPClientOptions{})
		res, err := c.Supported(ctx)
		if err != nil {
			t.Fatalf("Supported: %v", err)
		}
		if !res.Supports(x402.Version, x402.SchemeExact, x402.NetworkBaseSepolia) {
			t.Errorf("v2 exact on %s not listed: %+v", x402.NetworkBaseSepolia, res.Kinds)
		}
		for _, k := range [][3]any{{1, "exact", "eip155:84532"}, {2, "exact", "eip155:8453"}, {2, "upto", "eip155:8453"}} {
			if res.Supports(k[0].(int), k[1].(string), k[2].(string)) {
				t.Errorf("Supports%v = true, want false", k)
			}
		}
		if got := res.Signers["eip155:*"]; len(got) != 1 || got[0] != "0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf" {
			t.Errorf("signers = %v", res.Signers)
		}
	})

	t.Run("supported failures", func(t *testing.T) {
		tests := []struct {
			name string
			h    http.HandlerFunc
			want error
		}{
			{"5xx", reply(503, ``), ErrUnavailable},
			{"slow", hang, ErrTimeout},
			{"no kinds", reply(200, `{"kinds":[]}`), ErrBadResponse},
			{"incomplete kind", reply(200, `{"kinds":[{"x402Version":2,"scheme":"exact"}]}`), ErrBadResponse},
			{"400", reply(400, `{"kinds":[{"x402Version":2,"scheme":"exact","network":"eip155:84532"}]}`), ErrBadResponse},
			{"oversized", oversized, ErrBadResponse},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				c := newClient(t, tc.h, HTTPClientOptions{})
				_, err := c.Supported(ctx)
				wantErr(t, err, []error{tc.want})
			})
		}
	})
}

func TestNewHTTPClientRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "x402.org/facilitator", "ftp://x402.org", "https://", "https://x402.org/f?x=1", "://bad"} {
		if _, err := NewHTTPClient(u, HTTPClientOptions{}); err == nil {
			t.Errorf("NewHTTPClient(%q) = nil error", u)
		}
	}
	c, err := NewHTTPClient("https://x402.org/facilitator/", HTTPClientOptions{})
	if err != nil || c.base != "https://x402.org/facilitator" {
		t.Fatalf("NewHTTPClient = %+v, %v", c, err)
	}
	if c.verifyTimeout != DefaultVerifyTimeout || c.settleTimeout != DefaultSettleTimeout || c.supportedTimeout != DefaultSupportedTimeout {
		t.Errorf("default timeouts not applied: %+v", c)
	}
}

// TestClientNeverLogsSignature: logs carry a short prefix of the signature only.
func TestClientNeverLogsSignature(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	for _, h := range []http.HandlerFunc{reply(200, `{"isValid":true}`), reply(500, ``), hang} {
		c := newClient(t, h, HTTPClientOptions{Logger: log})
		_, _ = c.Verify(context.Background(), fixturePayload(), fixtureRequirements())
	}
	out := buf.String()
	if !strings.Contains(out, SignaturePrefix(fixtureSig)) {
		t.Fatalf("log lacks the signature prefix: %s", out)
	}
	if strings.Contains(out, fixtureSig) {
		t.Fatalf("log contains the full signature: %s", out)
	}
}
