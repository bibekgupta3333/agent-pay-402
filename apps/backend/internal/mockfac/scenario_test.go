package mockfac_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

func withScenarios(d *mockfac.Deps) { d.Scenarios = true }

func TestScenarioEndpointValidates(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		want int
	}{
		{"ok", []byte(`{"name":"ok"}`), http.StatusOK},
		{"ok with count", []byte(`{"name":"ok","count":3}`), http.StatusOK},
		{"unknown name", []byte(`{"name":"settle_404"}`), http.StatusBadRequest},
		{"wrong case", []byte(`{"name":"OK"}`), http.StatusBadRequest},
		{"empty name", []byte(`{}`), http.StatusBadRequest},
		{"negative count", []byte(`{"name":"ok","count":-1}`), http.StatusBadRequest},
		{"unknown key", []byte(`{"name":"ok","scenario":"ok"}`), http.StatusBadRequest},
		{"not json", []byte(`ok`), http.StatusBadRequest},
		{"trailing data", []byte(`{"name":"ok"} {"name":"ok"}`), http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, fac, _ := newTestRouter(t, withScenarios)
			if code := do(t, r, http.MethodPost, "/_scenario", tc.body, nil); code != tc.want {
				t.Fatalf("status %d, want %d", code, tc.want)
			}
			if s, _ := fac.Scenario(); s != mockfac.ScenarioOK {
				t.Fatalf("scenario = %q after %s", s, tc.body)
			}
		})
	}
}

func TestScenarioEndpointRecordsCount(t *testing.T) {
	r, fac, _ := newTestRouter(t, withScenarios)
	var got mockfac.ScenarioRequest
	if code := do(t, r, http.MethodPost, "/_scenario", []byte(`{"name":"ok","count":2}`), &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if s, n := fac.Scenario(); s != mockfac.ScenarioOK || n != 2 || got.Name != "ok" || got.Count != 2 {
		t.Fatalf("scenario = %q/%d, response %+v", s, n, got)
	}
}

// TestScenarioEndpointOffByDefault: without MOCKFAC_SCENARIOS the route does not exist.
func TestScenarioEndpointOffByDefault(t *testing.T) {
	r, _, _ := newTestRouter(t)
	if code := do(t, r, http.MethodPost, "/_scenario", []byte(`{"name":"ok"}`), nil); code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", code)
	}
}

func TestParseScenario(t *testing.T) {
	for _, want := range []mockfac.Scenario{
		mockfac.ScenarioOK, mockfac.ScenarioVerify5xx, mockfac.ScenarioSettle5xx,
		mockfac.ScenarioSettleTimeout, mockfac.ScenarioSettleLostResponse,
	} {
		if got, err := mockfac.ParseScenario(string(want)); err != nil || got != want {
			t.Errorf("ParseScenario(%q) = %q, %v", want, got, err)
		}
	}
	if _, err := mockfac.ParseScenario("verify_404"); !errors.Is(err, mockfac.ErrUnknownScenario) {
		t.Fatalf("ParseScenario(verify_404) err = %v", err)
	}
}

func TestScenarioVerify5xx(t *testing.T) {
	r, fac, _ := newTestRouter(t, withScenarios)
	setScenario(t, r, mockfac.ScenarioVerify5xx, 2)
	key := testKey(t)
	req := signedRequest(t, key, 1, nil)
	other := signedRequest(t, key, 2, nil)
	var settled x402.SettlementResponse
	if code := do(t, r, http.MethodPost, "/settle", other, &settled); code != http.StatusOK || !settled.Success {
		t.Fatalf("settle while verify fault is active = %d, %+v", code, settled)
	}
	for range 2 {
		if code := do(t, r, http.MethodPost, "/verify", req, nil); code != http.StatusInternalServerError {
			t.Fatalf("faulted verify = %d, want 500", code)
		}
	}
	if s, n := fac.Scenario(); s != mockfac.ScenarioOK || n != 0 {
		t.Fatalf("scenario after two verifies = %s/%d, want ok/0", s, n)
	}
	var verified mockfac.VerifyResponse
	if code := do(t, r, http.MethodPost, "/verify", req, &verified); code != http.StatusOK || !verified.IsValid {
		t.Fatalf("verify after fault expires = %d, %+v", code, verified)
	}
}

func TestScenarioSettle5xx(t *testing.T) {
	r, fac, _ := newTestRouter(t, withScenarios)
	setScenario(t, r, mockfac.ScenarioSettle5xx, 0)
	req := signedRequest(t, testKey(t), 3, nil)
	var verified mockfac.VerifyResponse
	if code := do(t, r, http.MethodPost, "/verify", req, &verified); code != http.StatusOK || !verified.IsValid {
		t.Fatalf("verify while settle fault is active = %d, %+v", code, verified)
	}
	for range 2 {
		var got x402.SettlementResponse
		if code := do(t, r, http.MethodPost, "/settle", req, &got); code != http.StatusInternalServerError ||
			got.Success || got.Transaction != "" {
			t.Fatalf("faulted settle = %d, %+v", code, got)
		}
	}
	if authorizationUsed(fac, req) {
		t.Fatal("settle_5xx recorded the nonce")
	}
	setScenario(t, r, mockfac.ScenarioOK, 0)
	var settled x402.SettlementResponse
	if code := do(t, r, http.MethodPost, "/settle", req, &settled); code != http.StatusOK || !settled.Success {
		t.Fatalf("settle after reset = %d, %+v", code, settled)
	}
}

func TestScenarioSettleTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, fac, _ := newTestRouter(t, withScenarios)
		setScenario(t, r, mockfac.ScenarioSettleTimeout, 1)
		req := signedRequest(t, testKey(t), 4, nil)
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		const clientTimeout = time.Second
		ctx, cancel := context.WithTimeout(t.Context(), clientTimeout)
		defer cancel()
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/settle", bytes.NewReader(raw))
		writer := httptest.NewRecorder()
		finished := make(chan any, 1)
		go func() {
			defer func() { finished <- recover() }()
			r.ServeHTTP(writer, request)
		}()

		synctest.Wait()
		if authorizationUsed(fac, req) {
			t.Fatal("settle_timeout recorded the nonce before the client deadline")
		}
		select {
		case result := <-finished:
			t.Fatalf("settle handler finished before the client deadline: %v", result)
		default:
		}

		time.Sleep(clientTimeout)
		synctest.Wait()
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("context error = %v, want client deadline", ctx.Err())
		}
		select {
		case result := <-finished:
			if result != http.ErrAbortHandler || writer.Body.Len() != 0 {
				t.Fatalf("settle handler returned %v and body %q, want aborted response", result, writer.Body)
			}
		default:
			t.Fatal("settle handler did not finish after the client deadline")
		}
		assertScenarioSettlement(t, r, fac, req)
	})
}

func TestScenarioSettleLostResponse(t *testing.T) {
	r, fac, _ := newTestRouter(t, withScenarios)
	setScenario(t, r, mockfac.ScenarioSettleLostResponse, 1)
	req := signedRequest(t, testKey(t), 5, nil)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := settleOverHTTP(t, ctx, srv, req); !errors.Is(err, io.EOF) {
		t.Fatalf("settle_lost_response = %v, want EOF", err)
	}
	assertScenarioSettlement(t, r, fac, req)
}

func TestScenarioSettleLostResponseScopedToPayer(t *testing.T) {
	r, fac, _ := newTestRouter(t, withScenarios)
	key := testKey(t)
	target := signedRequest(t, key, 5, nil)
	payer := target.PaymentPayload.Payload.Authorization.From
	body := mockfac.ScenarioRequest{Name: string(mockfac.ScenarioSettleLostResponse), Count: 1, Payer: payer}
	var ack mockfac.ScenarioRequest
	if status := do(t, r, http.MethodPost, "/_scenario", body, &ack); status != 200 || ack != body {
		t.Fatalf("arm scoped fault = %d %+v", status, ack)
	}
	otherKey, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var reply x402.SettlementResponse
	if status := do(t, r, http.MethodPost, "/settle", signedRequest(t, otherKey, 6, nil), &reply); status != 200 || !reply.Success {
		t.Fatalf("unrelated payer affected by scoped fault: %d %+v", status, reply)
	}
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := settleOverHTTP(t, ctx, server, target); !errors.Is(err, io.EOF) {
		t.Fatalf("scoped loss = %v, want EOF", err)
	}
	assertScenarioSettlement(t, r, fac, target)
	var next x402.SettlementResponse
	if status := do(t, r, http.MethodPost, "/settle", signedRequest(t, key, 7, nil), &next); status != 200 || !next.Success {
		t.Fatalf("scoped fault was not consumed: %d %+v", status, next)
	}
}

func setScenario(t *testing.T, r http.Handler, scenario mockfac.Scenario, count int) {
	t.Helper()
	body := mockfac.ScenarioRequest{Name: string(scenario), Count: count}
	if code := do(t, r, http.MethodPost, "/_scenario", body, nil); code != http.StatusOK {
		t.Fatalf("set scenario %s = %d", scenario, code)
	}
}

func settleOverHTTP(t *testing.T, ctx context.Context, srv *httptest.Server, req mockfac.Request) error {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/settle", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	response, err := srv.Client().Do(request)
	if response != nil {
		_ = response.Body.Close()
		t.Fatalf("received HTTP %d, want no response", response.StatusCode)
	}
	return err
}

func authorizationUsed(fac *mockfac.Facilitator, req mockfac.Request) bool {
	auth := req.PaymentPayload.Payload.Authorization
	var nonce [32]byte
	copy(nonce[:], common.FromHex(auth.Nonce))
	return fac.AuthorizationState(common.HexToAddress(auth.From), nonce)
}

func assertScenarioSettlement(t *testing.T, r http.Handler, fac *mockfac.Facilitator, req mockfac.Request) {
	t.Helper()
	if !authorizationUsed(fac, req) {
		t.Fatal("the nonce was not recorded")
	}
	var replay x402.SettlementResponse
	if code := do(t, r, http.MethodPost, "/settle", req, &replay); code != http.StatusOK ||
		replay.Success || replay.ErrorReason != mockfac.ReasonNonceUsed || replay.Transaction != "" {
		t.Fatalf("settlement replay = %d, %+v", code, replay)
	}
}
