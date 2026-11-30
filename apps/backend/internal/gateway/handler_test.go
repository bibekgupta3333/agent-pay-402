package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/facilitator"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

const (
	testGatewayURL = "https://gateway.example.test"
	testPayer      = "0x1111111111111111111111111111111111111111"
	testPayTo      = "0x2222222222222222222222222222222222222222"
	testNonce      = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testTx         = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func gatewayTestNow() time.Time { return time.Unix(1_800_000_000, 0).UTC() }

type gatewayCatalog struct {
	services []catalog.Service
	err      error
}

type memoryNonceClaims struct {
	mu     sync.Mutex
	claims map[string]struct{}
}

func (m *memoryNonceClaims) Claim(_ context.Context, payer, nonce string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := strings.ToLower(payer) + ":" + strings.ToLower(nonce)
	if _, exists := m.claims[key]; exists {
		return false, nil
	}
	m.claims[key] = struct{}{}
	return true, nil
}

func (m *memoryNonceClaims) Release(_ context.Context, payer, nonce string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.claims, strings.ToLower(payer)+":"+strings.ToLower(nonce))
	return nil
}

func (c gatewayCatalog) List(context.Context) ([]catalog.Service, error) {
	return c.services, c.err
}

func (c gatewayCatalog) Get(context.Context, string) (catalog.Service, error) {
	return catalog.Service{}, catalog.ErrNotFound
}

type gatewayFacilitator struct {
	verifyResult facilitator.VerifyResult
	verifyErr    error
	settlement   x402.SettlementResponse
	settleErr    error
	verifyCalls  int
	settleCalls  int
	lastPayload  x402.PaymentPayload
	lastReq      x402.PaymentRequirements
}

func (f *gatewayFacilitator) Verify(_ context.Context, payload x402.PaymentPayload, req x402.PaymentRequirements) (facilitator.VerifyResult, error) {
	f.verifyCalls++
	f.lastPayload = payload
	f.lastReq = req
	return f.verifyResult, f.verifyErr
}

func (f *gatewayFacilitator) Settle(_ context.Context, payload x402.PaymentPayload, req x402.PaymentRequirements) (x402.SettlementResponse, error) {
	f.settleCalls++
	f.lastPayload = payload
	f.lastReq = req
	return f.settlement, f.settleErr
}

func (*gatewayFacilitator) Supported(context.Context) (facilitator.SupportedResult, error) {
	return facilitator.SupportedResult{}, nil
}

type gatewayRoundTrip func(*http.Request) (*http.Response, error)

func (f gatewayRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func gatewayResponse(req *http.Request, status int, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}},
		Body: io.NopCloser(strings.NewReader(body)), Request: req,
	}
}

func TestGateway402Golden(t *testing.T) {
	upstreamCalls := 0
	client := &http.Client{Transport: gatewayRoundTrip(func(req *http.Request) (*http.Response, error) {
		upstreamCalls++
		return gatewayResponse(req, http.StatusOK, "application/json", "{}"), nil
	})}

	fac := &gatewayFacilitator{verifyResult: facilitator.VerifyResult{IsValid: true}}
	router := newGatewayRouter(t, fac, client)
	req := httptest.NewRequest(http.MethodGet, "/paid/market-data?symbol=ETH", nil)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusPaymentRequired {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusPaymentRequired, res.Body.String())
	}
	if got := upstreamCalls; got != 0 {
		t.Errorf("upstream calls = %d, want 0", got)
	}
	if fac.verifyCalls != 0 || fac.settleCalls != 0 {
		t.Errorf("facilitator calls = verify:%d settle:%d, want 0:0", fac.verifyCalls, fac.settleCalls)
	}
	header := res.Header().Get("PAYMENT-REQUIRED")
	if header == "" {
		t.Fatal("PAYMENT-REQUIRED header is missing")
	}
	got, err := base64.StdEncoding.DecodeString(header)
	if err != nil {
		t.Fatalf("decode PAYMENT-REQUIRED base64: %v", err)
	}
	golden, err := os.ReadFile("testdata/payment_required.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := json.Compact(&want, golden); err != nil {
		t.Fatalf("invalid PAYMENT-REQUIRED fixture: %v", err)
	}
	if !bytes.Equal(got, want.Bytes()) {
		t.Errorf("PAYMENT-REQUIRED JSON mismatch:\n got: %s\nwant: %s", got, want.Bytes())
	}
}

func TestHandlerDoesNotRouteNestedOrTraversalPaths(t *testing.T) {
	upstreamCalls := 0
	client := &http.Client{Transport: gatewayRoundTrip(func(req *http.Request) (*http.Response, error) {
		upstreamCalls++
		return gatewayResponse(req, http.StatusOK, "application/json", "{}"), nil
	})}

	fac := &gatewayFacilitator{verifyResult: facilitator.VerifyResult{IsValid: true, Payer: testPayer}}
	router := newGatewayRouter(t, fac, client)
	for _, requestPath := range []string{
		"/paid/market-data/extra",
		"/paid/market-data/../../premium-report",
	} {
		req := httptest.NewRequest(http.MethodGet, requestPath, nil)
		req.Header.Set(x402.HeaderPaymentSignature, encodePayload(t, paymentPayload(t)))
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want %d", requestPath, res.Code, http.StatusNotFound)
		}
	}
	if upstreamCalls != 0 || fac.verifyCalls != 0 || fac.settleCalls != 0 {
		t.Errorf("calls = upstream:%d verify:%d settle:%d, want 0:0:0", upstreamCalls, fac.verifyCalls, fac.settleCalls)
	}
}

func TestHandlerVerifiesForwardsAndSettlesSuccessfulUpstream(t *testing.T) {
	var gotMethod, gotPath, gotQuery string
	upstreamCalls := 0
	client := &http.Client{Transport: gatewayRoundTrip(func(r *http.Request) (*http.Response, error) {
		upstreamCalls++
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		return gatewayResponse(r, http.StatusOK, "application/json", `{"symbol":"ETH","price":2500}`), nil
	})}

	fac := &gatewayFacilitator{
		verifyResult: facilitator.VerifyResult{IsValid: true, Payer: testPayer},
		settlement: x402.SettlementResponse{
			Success: true, Transaction: testTx, Network: x402.NetworkBaseSepolia,
		},
	}
	payload := paymentPayload(t)
	payload.Resource.URL += "?symbol=ETH"
	router := newGatewayRouter(t, fac, client)
	req := httptest.NewRequest(http.MethodGet, "/paid/market-data?symbol=ETH", nil)
	req.Header.Set(x402.HeaderPaymentSignature, encodePayload(t, payload))
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusOK, res.Body.String())
	}
	if got := res.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if gotMethod != http.MethodGet || gotPath != "/market-data" || gotQuery != "symbol=ETH" {
		t.Errorf("forwarded request = %s %s?%s, want GET /market-data?symbol=ETH", gotMethod, gotPath, gotQuery)
	}
	if got := res.Body.String(); got != `{"symbol":"ETH","price":2500}` {
		t.Errorf("response body = %q", got)
	}
	if upstreamCalls != 1 || fac.verifyCalls != 1 || fac.settleCalls != 1 {
		t.Errorf("calls = upstream:%d verify:%d settle:%d, want 1:1:1", upstreamCalls, fac.verifyCalls, fac.settleCalls)
	}
	if fac.lastPayload.Payload.Authorization.Nonce != testNonce {
		t.Errorf("facilitator received nonce %q, want %q", fac.lastPayload.Payload.Authorization.Nonce, testNonce)
	}
	if got := fac.lastReq.Amount; got != money.Amount(5_000) {
		t.Errorf("facilitator requirement amount = %s, want 5000", got)
	}
	settlement, err := x402.DecodeSettlement(res.Header().Get(x402.HeaderPaymentResponse))
	if err != nil {
		t.Fatalf("decode PAYMENT-RESPONSE: %v", err)
	}
	if !settlement.Success || settlement.Transaction != testTx {
		t.Errorf("settlement = %#v, want successful transaction %s", settlement, testTx)
	}
}

func TestHandlerChecksOptionalResourceURL(t *testing.T) {
	for _, tt := range []struct {
		name     string
		resource *x402.ResourceInfo
		status   int
		calls    int
	}{
		{name: "omitted resource", status: http.StatusOK, calls: 1},
		{name: "different resource", resource: &x402.ResourceInfo{URL: testGatewayURL + "/paid/premium-report"}, status: http.StatusPaymentRequired},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			client := &http.Client{Transport: gatewayRoundTrip(func(req *http.Request) (*http.Response, error) {
				upstreamCalls.Add(1)
				return gatewayResponse(req, http.StatusOK, "application/json", `{}`), nil
			})}
			fac := &gatewayFacilitator{
				verifyResult: facilitator.VerifyResult{IsValid: true, Payer: testPayer},
				settlement: x402.SettlementResponse{
					Success: true, Transaction: testTx, Network: x402.NetworkBaseSepolia,
				},
			}
			payload := paymentPayload(t)
			payload.Resource = tt.resource
			req := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
			req.Header.Set(x402.HeaderPaymentSignature, encodePayload(t, payload))
			res := httptest.NewRecorder()
			newGatewayRouter(t, fac, client).ServeHTTP(res, req)
			if res.Code != tt.status {
				t.Fatalf("status = %d, want %d", res.Code, tt.status)
			}
			if int(upstreamCalls.Load()) != tt.calls || fac.verifyCalls != tt.calls || fac.settleCalls != tt.calls {
				t.Fatalf("calls = upstream:%d verify:%d settle:%d, want %d each", upstreamCalls.Load(), fac.verifyCalls, fac.settleCalls, tt.calls)
			}
		})
	}
}

func TestHandlerRejectsConcurrentReplayBeforeSecondUpstreamCall(t *testing.T) {
	entered := make(chan struct{})
	continueUpstream := make(chan struct{})
	var upstreamCalls atomic.Int32
	client := &http.Client{Transport: gatewayRoundTrip(func(req *http.Request) (*http.Response, error) {
		if upstreamCalls.Add(1) == 1 {
			close(entered)
			<-continueUpstream
		}
		return gatewayResponse(req, http.StatusOK, "application/json", `{"ok":true}`), nil
	})}
	fac := &gatewayFacilitator{
		verifyResult: facilitator.VerifyResult{IsValid: true, Payer: testPayer},
		settlement:   x402.SettlementResponse{Success: true, Transaction: testTx, Network: x402.NetworkBaseSepolia},
	}
	router := newGatewayRouter(t, fac, client)
	header := encodePayload(t, paymentPayload(t))

	first := httptest.NewRecorder()
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		req := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
		req.Header.Set(x402.HeaderPaymentSignature, header)
		router.ServeHTTP(first, req)
	}()
	<-entered

	secondReq := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
	secondReq.Header.Set(x402.HeaderPaymentSignature, header)
	second := httptest.NewRecorder()
	router.ServeHTTP(second, secondReq)
	close(continueUpstream)
	<-firstDone

	if first.Code != http.StatusOK {
		t.Errorf("first status = %d, want %d; body=%s", first.Code, http.StatusOK, first.Body.String())
	}
	if second.Code != http.StatusPaymentRequired {
		t.Errorf("replay status = %d, want %d; body=%s", second.Code, http.StatusPaymentRequired, second.Body.String())
	}
	if got := upstreamCalls.Load(); got != 1 || fac.verifyCalls != 1 || fac.settleCalls != 1 {
		t.Errorf("calls = upstream:%d verify:%d settle:%d, want 1:1:1", got, fac.verifyCalls, fac.settleCalls)
	}
}

func TestHandlerRetainsNonceAfterUpstreamFailureWithoutSettlement(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
	}{
		{name: "upstream 402", status: http.StatusPaymentRequired},
		{name: "upstream 503", status: http.StatusServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			upstreamCalls := 0
			client := &http.Client{Transport: gatewayRoundTrip(func(req *http.Request) (*http.Response, error) {
				upstreamCalls++
				return gatewayResponse(req, tt.status, "text/plain; charset=utf-8", "upstream failure\n"), nil
			})}
			fac := &gatewayFacilitator{verifyResult: facilitator.VerifyResult{IsValid: true, Payer: testPayer}}
			router := newGatewayRouter(t, fac, client)
			header := encodePayload(t, paymentPayload(t))
			req := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
			req.Header.Set(x402.HeaderPaymentSignature, header)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)

			if res.Code != http.StatusBadGateway {
				t.Errorf("status = %d, want %d", res.Code, http.StatusBadGateway)
			}
			if !strings.Contains(res.Body.String(), "upstream_failed") || strings.Contains(res.Body.String(), "upstream failure") {
				t.Errorf("response body = %q, want generic upstream_failed", res.Body.String())
			}
			if upstreamCalls != 1 || fac.verifyCalls != 1 || fac.settleCalls != 0 {
				t.Errorf("calls = upstream:%d verify:%d settle:%d, want 1:1:0", upstreamCalls, fac.verifyCalls, fac.settleCalls)
			}
			if got := res.Header().Get(x402.HeaderPaymentResponse); got != "" {
				t.Errorf("PAYMENT-RESPONSE = %q, want absent when upstream fails", got)
			}
			if got := res.Header().Get(HeaderSettlementSkipped); got != testNonce {
				t.Errorf("settlement skip nonce = %q, want %q", got, testNonce)
			}

			replayReq := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
			replayReq.Header.Set(x402.HeaderPaymentSignature, header)
			replay := httptest.NewRecorder()
			router.ServeHTTP(replay, replayReq)
			if replay.Code != http.StatusPaymentRequired {
				t.Errorf("replay status = %d, want %d", replay.Code, http.StatusPaymentRequired)
			}
			if got := replay.Header().Get(HeaderSettlementSkipped); got != "" {
				t.Errorf("replay included a definitive no-settlement marker: %q", got)
			}
			if upstreamCalls != 1 || fac.verifyCalls != 1 || fac.settleCalls != 0 {
				t.Errorf("calls after replay = upstream:%d verify:%d settle:%d, want 1:1:0", upstreamCalls, fac.verifyCalls, fac.settleCalls)
			}
		})
	}
}

type gatewayReaderFunc func([]byte) (int, error)

func (f gatewayReaderFunc) Read(p []byte) (int, error) { return f(p) }

func TestHandlerRetainsNonceWhenUpstreamResponseCannotBeRead(t *testing.T) {
	tests := []struct {
		name string
		body func() io.ReadCloser
	}{
		{
			name: "oversized response",
			body: func() io.ReadCloser {
				return io.NopCloser(strings.NewReader(strings.Repeat("x", responseLimit+1)))
			},
		},
		{
			name: "interrupted response",
			body: func() io.ReadCloser {
				return io.NopCloser(gatewayReaderFunc(func(p []byte) (int, error) {
					return copy(p, "partial response"), errors.New("upstream read interrupted")
				}))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			client := &http.Client{Transport: gatewayRoundTrip(func(req *http.Request) (*http.Response, error) {
				upstreamCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       tt.body(),
					Request:    req,
				}, nil
			})}
			fac := &gatewayFacilitator{verifyResult: facilitator.VerifyResult{IsValid: true, Payer: testPayer}}
			router := newGatewayRouter(t, fac, client)
			header := encodePayload(t, paymentPayload(t))

			firstReq := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
			firstReq.Header.Set(x402.HeaderPaymentSignature, header)
			first := httptest.NewRecorder()
			router.ServeHTTP(first, firstReq)
			if first.Code != http.StatusBadGateway {
				t.Fatalf("first status = %d, want %d; body=%s", first.Code, http.StatusBadGateway, first.Body.String())
			}

			replayReq := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
			replayReq.Header.Set(x402.HeaderPaymentSignature, header)
			replay := httptest.NewRecorder()
			router.ServeHTTP(replay, replayReq)
			if replay.Code != http.StatusPaymentRequired {
				t.Errorf("replay status = %d, want %d; body=%s", replay.Code, http.StatusPaymentRequired, replay.Body.String())
			}
			if got := upstreamCalls.Load(); got != 1 {
				t.Errorf("upstream calls = %d, want 1 after replay", got)
			}
			if fac.verifyCalls != 1 || fac.settleCalls != 0 {
				t.Errorf("facilitator calls = verify:%d settle:%d, want 1:0", fac.verifyCalls, fac.settleCalls)
			}
		})
	}
}

func TestHandlerUnknownSettlementWithholdsBodyAndDoesNotRetry(t *testing.T) {
	upstreamCalls := 0
	client := &http.Client{Transport: gatewayRoundTrip(func(req *http.Request) (*http.Response, error) {
		upstreamCalls++
		return gatewayResponse(req, http.StatusOK, "application/json", `{"secret":"paid content"}`), nil
	})}

	fac := &gatewayFacilitator{
		verifyResult: facilitator.VerifyResult{IsValid: true, Payer: testPayer},
		settleErr:    facilitator.ErrOutcomeUnknown,
	}
	router := newGatewayRouter(t, fac, client)
	req := httptest.NewRequest(http.MethodGet, "/paid/market-data", nil)
	req.Header.Set(x402.HeaderPaymentSignature, encodePayload(t, paymentPayload(t)))
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusPaymentRequired {
		t.Errorf("status = %d, want %d", res.Code, http.StatusPaymentRequired)
	}
	if strings.Contains(res.Body.String(), "paid content") {
		t.Errorf("upstream body leaked after unknown settlement outcome: %q", res.Body.String())
	}
	if upstreamCalls != 1 || fac.verifyCalls != 1 || fac.settleCalls != 1 {
		t.Errorf("calls = upstream:%d verify:%d settle:%d, want exactly 1:1:1", upstreamCalls, fac.verifyCalls, fac.settleCalls)
	}
	settlement, err := x402.DecodeSettlement(res.Header().Get(x402.HeaderPaymentResponse))
	if err != nil {
		t.Fatalf("decode PAYMENT-RESPONSE: %v", err)
	}
	if settlement.Success || settlement.ErrorReason != x402.ReasonUnexpectedSettleError {
		t.Errorf("settlement = %#v, want failed unexpected_settle_error", settlement)
	}
}

func newGatewayRouter(t *testing.T, fac *gatewayFacilitator, upstreamHTTP *http.Client) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	service := catalog.Service{
		ID: "market-data", Method: http.MethodGet, GatewayPath: "/paid/market-data",
		UpstreamURL: "http://merchant.example.test/market-data", Price: money.Amount(5_000),
		Network: x402.NetworkBaseSepolia, Asset: x402.USDCBaseSepolia, PayTo: testPayTo,
		MaxTimeoutSeconds: 300,
	}
	router := gin.New()
	router.Use(httpapi.Problems(slog.New(slog.DiscardHandler)))
	NewHandler(Deps{
		Catalog: gatewayCatalog{services: []catalog.Service{service}}, Facilitator: fac,
		NonceClaims: &memoryNonceClaims{claims: make(map[string]struct{})},
		Clock:       clock.NewFake(gatewayTestNow()), GatewayPublicURL: testGatewayURL,
		UpstreamHTTP: upstreamHTTP,
	}).Register(router)
	return router
}

func paymentPayload(t *testing.T) x402.PaymentPayload {
	t.Helper()
	req := x402.PaymentRequirements{
		Scheme: x402.SchemeExact, Network: x402.NetworkBaseSepolia, Amount: money.Amount(5_000),
		Asset: x402.USDCBaseSepolia, PayTo: testPayTo, MaxTimeoutSeconds: 300,
		Extra: x402.Extra{Name: "USDC", Version: "2"},
	}
	return x402.PaymentPayload{
		X402Version: x402.Version,
		Resource:    &x402.ResourceInfo{URL: testGatewayURL + "/paid/market-data"},
		Accepted:    req,
		Payload: x402.ExactPayload{
			Signature: "0x" + strings.Repeat("00", 65),
			Authorization: x402.Authorization{
				From: testPayer, To: testPayTo, Value: money.Amount(5_000),
				ValidAfter: 0, ValidBefore: x402.Timestamp(gatewayTestNow().Unix() + 120), Nonce: testNonce,
			},
		},
	}
}

func encodePayload(t *testing.T, payload x402.PaymentPayload) string {
	t.Helper()
	header, err := x402.EncodePayload(payload)
	if err != nil {
		t.Fatalf("encode PAYMENT-SIGNATURE: %v", err)
	}
	return header
}
