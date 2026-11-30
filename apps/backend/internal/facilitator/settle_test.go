package facilitator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	settledBody = `{"success":true,"transaction":"` + fixtureTx + `","network":"eip155:84532","payer":"` + fixturePayer + `"}`
	pendingBody = `{"success":false,"errorReason":"settlement_pending","transaction":"` + fixtureTx + `","network":"eip155:84532"}`
	failedBody  = `{"success":false,"errorReason":"insufficient_funds","transaction":"","network":"eip155:84532"}`
	replayBody  = `{"success":false,"errorReason":"invalid_exact_evm_nonce_already_used","transaction":"","network":"eip155:84532"}`
	openBody    = `{"success":false,"errorReason":"unexpected_settle_error","transaction":"","network":"eip155:84532"}`
)

// wantUnknown: the settle error must read "may have settled" and nothing else (D-17).
func wantUnknown(t *testing.T, err error, also ...error) {
	t.Helper()
	wantErr(t, err, append([]error{ErrOutcomeUnknown}, also...), ErrUnavailable)
	if NotSent(err) {
		t.Errorf("NotSent(%v) = true for an unknown outcome", err)
	}
}

// wantNotSent: the settle error proves nothing reached the facilitator.
func wantNotSent(t *testing.T, err error, also ...error) {
	t.Helper()
	wantErr(t, err, append([]error{ErrUnavailable}, also...), ErrOutcomeUnknown)
	if !NotSent(err) {
		t.Errorf("NotSent(%v) = false, want true", err)
	}
}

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
		if err != nil || !res.Success || res.Transaction != fixtureTx || !res.Definite() {
			t.Fatalf("Settle = %+v, %v", res, err)
		}
	})

	t.Run("settled with the required amount", func(t *testing.T) {
		c := newClient(t, reply(200, `{"success":true,"transaction":"`+fixtureTx+`","network":"eip155:84532","amount":"10000"}`), HTTPClientOptions{})
		res, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		if err != nil || res.Amount == nil || *res.Amount != 10000 {
			t.Fatalf("Settle = %+v, %v", res, err)
		}
	})

	// D-18: settlement_pending and unexpected_settle_error are answers, but open ones.
	t.Run("open failures are values that are not definite", func(t *testing.T) {
		for _, body := range []string{pendingBody, openBody} {
			c := newClient(t, reply(200, body), HTTPClientOptions{})
			res, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
			if err != nil || res.Success || res.Definite() {
				t.Fatalf("%s: Settle = %+v (definite %v), %v", body, res, res.Definite(), err)
			}
		}
		c := newClient(t, reply(200, pendingBody), HTTPClientOptions{})
		if res, _ := c.Settle(ctx, fixturePayload(), fixtureRequirements()); res.Transaction != fixtureTx {
			t.Fatalf("settlement_pending lost its tx hash: %+v", res)
		}
	})

	t.Run("consumed nonce requires reconciliation", func(t *testing.T) {
		c := newClient(t, reply(400, replayBody), HTTPClientOptions{})
		res, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		if err != nil || res.Success || res.Definite() || res.ErrorReason != "invalid_exact_evm_nonce_already_used" {
			t.Fatalf("Settle = %+v (definite %v), %v", res, res.Definite(), err)
		}
	})

	t.Run("malformed settlement stays unknown", func(t *testing.T) {
		c := newClient(t, reply(400, `{"success":false,"network":"eip155:84532"}`), HTTPClientOptions{})
		_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		wantUnknown(t, err, ErrBadResponse)
	})

	t.Run("definite failure is a value", func(t *testing.T) {
		for _, status := range []int{200, 400} {
			c := newClient(t, reply(status, failedBody), HTTPClientOptions{})
			res, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
			if err != nil || res.Success || res.ErrorReason != "insufficient_funds" || !res.Definite() {
				t.Fatalf("HTTP %d: Settle = %+v, %v", status, res, err)
			}
		}
	})

	// D-17: once the request may have reached the facilitator, no error may read as "failed".
	t.Run("slow server is an unknown outcome, not unavailable", func(t *testing.T) {
		c := newClient(t, hang, HTTPClientOptions{})
		_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		wantUnknown(t, err, ErrTimeout)
	})

	t.Run("timeout mid-body after the headers is an unknown outcome", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(200)
			_, _ = io.WriteString(w, `{"success":true,`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}, HTTPClientOptions{})
		_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		wantUnknown(t, err, ErrTimeout)
	})

	t.Run("caller deadline mid-flight is an unknown outcome", func(t *testing.T) {
		c := newClient(t, hang, HTTPClientOptions{})
		cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		_, err := c.Settle(cctx, fixturePayload(), fixtureRequirements())
		wantUnknown(t, err, ErrTimeout)
	})

	t.Run("caller cancel mid-flight is an unknown outcome", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			cancel()
			hang(w, r)
		}, HTTPClientOptions{})
		_, err := c.Settle(cctx, fixturePayload(), fixtureRequirements())
		wantUnknown(t, err, ErrCanceled)
	})

	t.Run("caller context already done is not sent", func(t *testing.T) {
		var hits atomic.Int32
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) { hits.Add(1); reply(200, settledBody)(w, r) }, HTTPClientOptions{})
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := c.Settle(cctx, fixturePayload(), fixtureRequirements())
		wantNotSent(t, err, ErrCanceled)
		dctx, dcancel := context.WithDeadline(ctx, time.Unix(0, 0))
		defer dcancel()
		_, err = c.Settle(dctx, fixturePayload(), fixtureRequirements())
		wantNotSent(t, err, ErrTimeout)
		if n := hits.Load(); n != 0 {
			t.Fatalf("server got %d requests", n)
		}
	})

	t.Run("connection refused is not sent", func(t *testing.T) {
		c := newClientFor(t, closedURL(t), HTTPClientOptions{})
		_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		wantNotSent(t, err)
	})

	t.Run("TLS handshake failure is not sent", func(t *testing.T) {
		srv := httptest.NewTLSServer(reply(200, settledBody))
		t.Cleanup(srv.Close)
		// The default client does not trust the test certificate: the handshake fails.
		// Give race builds time to report the certificate error before the request expires.
		c := newClientFor(t, srv.URL, HTTPClientOptions{SettleTimeout: 3 * time.Second})
		_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
		wantNotSent(t, err)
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
			"success on 202":     reply(202, settledBody),
			"other payer":        reply(200, `{"success":true,"transaction":"`+fixtureTx+`","network":"eip155:84532","payer":"`+fixturePayTo+`"}`),
			"other amount":       reply(200, `{"success":true,"transaction":"`+fixtureTx+`","network":"eip155:84532","amount":"10001"}`),
			"redirect":           http.RedirectHandler("https://example.com/settle", http.StatusTemporaryRedirect).ServeHTTP,
			"404 html":           reply(404, `<html>not found</html>`),
			"empty 200":          reply(200, ``),
		}
		for name, h := range tests {
			t.Run(name, func(t *testing.T) {
				c := newClient(t, h, HTTPClientOptions{})
				_, err := c.Settle(ctx, fixturePayload(), fixtureRequirements())
				wantUnknown(t, err)
			})
		}
	})
}

// roundTripFunc fakes the transport so failures can happen at an exact point of the exchange.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSettleCustomTransportErrorIsUnknown(t *testing.T) {
	var sent atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Store(r.Method == http.MethodPost && r.URL.Path == "/settle")
		reply(200, settledBody)(w, r)
	}))
	t.Cleanup(server.Close)

	transport := server.Client().Transport
	dialErr := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	c := newClientFor(t, server.URL, HTTPClientOptions{HTTP: &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			// An injected transport may send using a context without the client's trace.
			res, err := transport.RoundTrip(r.WithContext(context.Background()))
			if err != nil {
				return nil, err
			}
			_ = res.Body.Close()
			return nil, dialErr
		}),
	}})
	_, err := c.Settle(context.Background(), fixturePayload(), fixtureRequirements())
	wantUnknown(t, err, dialErr)
	if !sent.Load() {
		t.Fatal("facilitator did not receive the settle request")
	}
}

func TestSettleEncodingFailureIsNotSent(t *testing.T) {
	c := newClientFor(t, "http://facilitator.test", HTTPClientOptions{HTTP: &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatal("transport called for an unencodable request")
			return nil, nil
		}),
	}})
	payload := fixturePayload()
	payload.Extensions = map[string]json.RawMessage{"bad": json.RawMessage("{")}
	_, err := c.Settle(context.Background(), payload, fixtureRequirements())
	wantNotSent(t, err)
	var marshalErr *json.MarshalerError
	if !errors.As(err, &marshalErr) {
		t.Fatalf("error = %v, want a json.MarshalerError in the chain", err)
	}
}
