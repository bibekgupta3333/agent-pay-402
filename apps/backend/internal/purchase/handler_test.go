package purchase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

const (
	goodPurchaseKey = "apk_test_purchase"
	otherAgentKey   = "apk_test_other"
	serviceID       = "0193a0b1-1111-7000-8000-000000000001"
	agentID         = "0193a0a0-0000-7000-8000-000000000001"
)

type memoryPurchase struct {
	payment  Payment
	response *UpstreamResponse
	hash     [32]byte
}

type fakePurchaseRepo struct {
	mu    sync.Mutex
	byKey map[string]memoryPurchase
	byID  map[string]memoryPurchase
}

func newFakePurchaseRepo() *fakePurchaseRepo {
	return &fakePurchaseRepo{byKey: map[string]memoryPurchase{}, byID: map[string]memoryPurchase{}}
}

func (r *fakePurchaseRepo) Create(_ context.Context, p Payment, key string, hash [32]byte, _ json.RawMessage) (Payment, *UpstreamResponse, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	index := p.AgentID + ":" + key
	if old, ok := r.byKey[index]; ok {
		if old.hash != hash {
			return Payment{}, nil, false, ErrIdempotencyConflict
		}
		return old.payment, old.response, true, nil
	}
	row := memoryPurchase{payment: p, hash: hash}
	r.byKey[index], r.byID[p.ID] = row, row
	return p, nil, false, nil
}

func (r *fakePurchaseRepo) Complete(_ context.Context, owner, id string, state State, response *UpstreamResponse, payer, txHash *string, settledAt *time.Time) (Payment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.byID[id]
	if !ok || row.payment.AgentID != owner {
		return Payment{}, ErrNotFound
	}
	if row.payment.State == StatePending {
		row.payment.State, row.payment.Payer, row.payment.TxHash, row.payment.SettledAt = state, payer, txHash, settledAt
		row.response = response
		r.byID[id] = row
		for k, v := range r.byKey {
			if v.payment.ID == id {
				r.byKey[k] = row
			}
		}
	}
	return row.payment, nil
}

func (r *fakePurchaseRepo) Get(_ context.Context, owner, id string) (Payment, *UpstreamResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.byID[id]
	if !ok || row.payment.AgentID != owner {
		return Payment{}, nil, ErrNotFound
	}
	return row.payment, row.response, nil
}

type fakePurchaseCatalog struct{}

func (fakePurchaseCatalog) List(context.Context) ([]catalog.Service, error) { return nil, nil }
func (fakePurchaseCatalog) Get(_ context.Context, id string) (catalog.Service, error) {
	if id != serviceID {
		return catalog.Service{}, catalog.ErrNotFound
	}
	return catalog.Service{ID: serviceID, Price: money.Amount(50000), Network: catalog.NetworkBaseSepolia,
		Asset: "0x036cbd53842c5426634e7929541ec2318f3dcf7e", PayTo: "0x9a1b3c00000000000000000000000000000077e0"}, nil
}

type fakePurchaseKeys struct{}

func (fakePurchaseKeys) LookupByKeyHash(_ context.Context, h [32]byte) (httpapi.AgentPrincipal, error) {
	switch h {
	case sha256.Sum256([]byte(goodPurchaseKey)):
		return httpapi.AgentPrincipal{AgentID: agentID, Status: httpapi.AgentActive}, nil
	case sha256.Sum256([]byte(otherAgentKey)):
		return httpapi.AgentPrincipal{AgentID: "0193a0a0-0000-7000-8000-000000000002", Status: httpapi.AgentActive}, nil
	default:
		return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
	}
}

type countingProcessor struct {
	mu      sync.Mutex
	calls   int
	outcome Outcome
	err     error
}

func (p *countingProcessor) Process(_ context.Context, _ Payment, _ json.RawMessage) (Outcome, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	return p.outcome, p.err
}

func (p *countingProcessor) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func purchaseRouter(t *testing.T, processor Processor) *httpapi.Router {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ready := httpapi.NewReadiness()
	ready.Set(true)
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	rt := httpapi.NewRouter(httpapi.Deps{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: clk, Ready: ready,
		Auth: httpapi.NewAuthenticator(fakePurchaseKeys{}, config.Secret{}),
	})
	service := NewService(newFakePurchaseRepo(), fakePurchaseCatalog{}, processor, clk, rand.Reader)
	NewHandler(service).Register(rt.Agent)
	return rt
}

func purchaseRequest(h http.Handler, method, path, token, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const validBody = `{"service_id":"` + serviceID + `","request":{"query":{"ticker":"ETH"}}}`

func TestPurchaseRequiresAgentAndIdempotencyKey(t *testing.T) {
	rt := purchaseRouter(t, &countingProcessor{})
	if rec := purchaseRequest(rt, http.MethodPost, "/v1/purchases", "", "", validBody); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, body %s", rec.Code, rec.Body)
	}
	if rec := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "", validBody); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "idempotency_key_required") {
		t.Fatalf("missing key status = %d, body %s", rec.Code, rec.Body)
	}
}

func TestPurchasePendingIsDurableAndRetryDoesNotProcessAgain(t *testing.T) {
	processor := &countingProcessor{outcome: Outcome{State: StatePending}}
	rt := purchaseRouter(t, processor)
	first := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "research-1", validBody)
	if first.Code != http.StatusAccepted || !strings.Contains(first.Body.String(), `"state":"UNKNOWN"`) {
		t.Fatalf("first status = %d, body %s", first.Code, first.Body)
	}
	var envelope Envelope
	if err := json.Unmarshal(first.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	second := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "research-1", validBody)
	if second.Code != http.StatusAccepted || second.Header().Get("Idempotent-Replayed") != "true" || !strings.Contains(second.Body.String(), envelope.Payment.ID) {
		t.Fatalf("replay status = %d, headers %v, body %s", second.Code, second.Header(), second.Body)
	}
	if got := processor.callCount(); got != 1 {
		t.Fatalf("processor calls = %d, want one", got)
	}
	changed := strings.Replace(validBody, "ETH", "BTC", 1)
	rec := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "research-1", changed)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "idempotency_conflict") {
		t.Fatalf("changed retry status = %d, body %s", rec.Code, rec.Body)
	}
	if got := processor.callCount(); got != 1 {
		t.Fatalf("conflicting retry called processor %d times", got)
	}
}

func TestPurchaseSettledResultAndOwnerScopedGet(t *testing.T) {
	processor := &countingProcessor{outcome: Outcome{State: StateSettled, Response: &UpstreamResponse{
		Status: http.StatusOK, Headers: map[string]string{"content-type": "application/json"}, Body: json.RawMessage(`{"ticker":"ETH"}`),
	}}}
	rt := purchaseRouter(t, processor)
	created := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "research-2", validBody)
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), `"amount":"50000"`) || !strings.Contains(created.Body.String(), `"state":"SETTLED"`) {
		t.Fatalf("settled status = %d, body %s", created.Code, created.Body)
	}
	var envelope Envelope
	if err := json.Unmarshal(created.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	path := "/v1/purchases/" + envelope.Payment.ID
	got := purchaseRequest(rt, http.MethodGet, path, goodPurchaseKey, "", "")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"ticker":"ETH"`) {
		t.Fatalf("get status = %d, body %s", got.Code, got.Body)
	}
	foreign := purchaseRequest(rt, http.MethodGet, path, otherAgentKey, "", "")
	if foreign.Code != http.StatusNotFound {
		t.Fatalf("foreign agent get status = %d, body %s", foreign.Code, foreign.Body)
	}
}

func TestPurchaseProcessorErrorStaysUnknown(t *testing.T) {
	processor := &countingProcessor{err: errors.New("facilitator timeout")}
	rt := purchaseRouter(t, processor)
	rec := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "research-3", validBody)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"state":"UNKNOWN"`) {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
}

func TestConcurrentSameKeyProcessesOnce(t *testing.T) {
	processor := &countingProcessor{outcome: Outcome{State: StatePending}}
	rt := purchaseRouter(t, processor)
	const callers = 32
	responses := make(chan *httptest.ResponseRecorder, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			responses <- purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "concurrent", validBody)
		}()
	}
	wg.Wait()
	close(responses)
	var id string
	for rec := range responses {
		if rec.Code != http.StatusAccepted {
			t.Errorf("concurrent status = %d, body %s", rec.Code, rec.Body)
			continue
		}
		var body Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Errorf("decode response: %v", err)
			continue
		}
		if id == "" {
			id = body.Payment.ID
		} else if body.Payment.ID != id {
			t.Errorf("purchase ID = %s, want shared ID %s", body.Payment.ID, id)
		}
	}
	if got := processor.callCount(); got != 1 {
		t.Fatalf("processor calls = %d, want one", got)
	}
}

func TestPurchaseAllowsOmittedOptionalRequest(t *testing.T) {
	processor := &countingProcessor{outcome: Outcome{State: StatePending}}
	rt := purchaseRouter(t, processor)
	rec := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "optional-request",
		`{"service_id":"`+serviceID+`"}`)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"state":"UNKNOWN"`) {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
}

func TestPurchaseValidation(t *testing.T) {
	rt := purchaseRouter(t, &countingProcessor{})
	bodies := []string{
		`{`,
		`{"service_id":"` + serviceID + `","request":{"ticker":"ETH"},"max_amount":"0"}`,
		`{"service_id":"` + serviceID + `","request":{"ticker":"ETH"},"extra":true}`,
		`{"service_id":"missing","request":{"ticker":"ETH"}}`,
		`{"service_id":"` + serviceID + `","request":null}`,
		`{"service_id":"` + serviceID + `","request":[]}`,
	}
	for i, body := range bodies {
		rec := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "validate-"+string(rune('a'+i)), body)
		if rec.Code < 400 {
			t.Errorf("body %s: status = %d, body %s", body, rec.Code, rec.Body)
		}
	}
}
