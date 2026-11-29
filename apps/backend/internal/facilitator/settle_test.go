package facilitator

import (
	"context"
	"net/http"
	"testing"
	"time"
)

const (
	settledBody = `{"success":true,"transaction":"` + fixtureTx + `","network":"eip155:84532","payer":"` + fixturePayer + `"}`
	pendingBody = `{"success":false,"errorReason":"settlement_pending","transaction":"` + fixtureTx + `","network":"eip155:84532"}`
	failedBody  = `{"success":false,"errorReason":"invalid_exact_evm_nonce_already_used","transaction":"","network":"eip155:84532"}`
)

func TestFacilitatorClientSettle(t *testing.T) {
	ctx := context.Background()

	t.Run("settled", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/settle" {
				t.Errorf("got %s %s, want POST /settle", r.Method, r.URL.Path)
			}
			if req := decodeRequest(t, r); req.PaymentPayload.Payload.Authorization.Nonce != fixtureNonce {
				t.Errorf("request body = %+v", req)
			}
			reply(200, settledBody)(w, r)
		}, HTTPClientOptions{})
		res, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		if err != nil || !res.Success || res.Transaction != fixtureTx {
			t.Fatalf("Settle = %+v, %v", res, err)
		}
	})

	// D-18: settlement_pending is not terminal and its tx hash must reach the caller.
	t.Run("settlement_pending is a value with the tx hash", func(t *testing.T) {
		c := newClient(t, reply(200, pendingBody), HTTPClientOptions{})
		res, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		if err != nil || res.Success || res.ErrorReason != "settlement_pending" || res.Transaction != fixtureTx {
			t.Fatalf("Settle = %+v, %v", res, err)
		}
	})

	t.Run("definite failure is a value", func(t *testing.T) {
		for _, status := range []int{200, 400} {
			c := newClient(t, reply(status, failedBody), HTTPClientOptions{})
			res, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
			if err != nil || res.Success || res.ErrorReason != "invalid_exact_evm_nonce_already_used" {
				t.Fatalf("HTTP %d: Settle = %+v, %v", status, res, err)
			}
		}
	})

	// D-17: once the request may have reached the facilitator, no error may read as "failed".
	t.Run("slow server is an unknown outcome, not unavailable", func(t *testing.T) {
		c := newClient(t, hang, HTTPClientOptions{})
		_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		wantErr(t, err, []error{ErrOutcomeUnknown, ErrTimeout})
	})

	t.Run("caller deadline mid-flight is an unknown outcome", func(t *testing.T) {
		c := newClient(t, hang, HTTPClientOptions{})
		cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		_, err := c.Settle(cctx, fixturePayload(), fixtureRequirements())
		wantErr(t, err, []error{ErrOutcomeUnknown, ErrTimeout})
	})

	t.Run("caller cancel mid-flight is an unknown outcome", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			cancel()
			hang(w, r)
		}, HTTPClientOptions{})
		_, err := c.Settle(cctx, fixturePayload(), fixtureRequirements())
		wantErr(t, err, []error{ErrOutcomeUnknown})
	})

	t.Run("connection refused is unavailable and nothing was sent", func(t *testing.T) {
		c := newClientFor(t, closedURL(t), HTTPClientOptions{})
		_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		wantErr(t, err, []error{ErrUnavailable}, ErrOutcomeUnknown)
	})

	t.Run("unknown outcomes", func(t *testing.T) {
		tests := map[string]http.HandlerFunc{
			"500":                reply(500, failedBody),
			"502 no body":        reply(502, ``),
			"429":                reply(429, ``),
			"oversized body":     oversized,
			"malformed json":     reply(200, `{"success":tru`),
			"repeated key":       reply(200, `{"success":false,"success":true,"transaction":"`+fixtureTx+`","network":"eip155:84532"}`),
			"success without tx": reply(200, `{"success":true,"transaction":"","network":"eip155:84532"}`),
			"pending without tx": reply(200, `{"success":false,"errorReason":"settlement_pending","transaction":"","network":"eip155:84532"}`),
			"wrong network":      reply(200, `{"success":true,"transaction":"`+fixtureTx+`","network":"eip155:8453"}`),
			"success on 4xx":     reply(400, settledBody),
			"other payer":        reply(200, `{"success":true,"transaction":"`+fixtureTx+`","network":"eip155:84532","payer":"`+fixturePayTo+`"}`),
			"redirect":           http.RedirectHandler("https://example.com/settle", http.StatusTemporaryRedirect).ServeHTTP,
			"404 html":           reply(404, `<html>not found</html>`),
			"empty 200":          reply(200, ``),
		}
		for name, h := range tests {
			t.Run(name, func(t *testing.T) {
				c := newClient(t, h, HTTPClientOptions{})
				_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
				wantErr(t, err, []error{ErrOutcomeUnknown})
			})
		}
	})
}
