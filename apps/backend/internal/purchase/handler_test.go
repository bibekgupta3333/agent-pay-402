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
	mu          sync.Mutex
	byKey       map[string]memoryPurchase
	byID        map[string]memoryPurchase
	completeErr error
}

func newFakePurchaseRepo() *fakePurchaseRepo {
	return &fakePurchaseRepo{byKey: map[string]memoryPurchase{}, byID: map[string]memoryPurchase{}}
}

func (r *fakePurchaseRepo) FindByKey(_ context.Context, owner, key string) (Payment, *UpstreamResponse, [32]byte, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.byKey[owner+":"+key]
	if !ok {
		return Payment{}, nil, [32]byte{}, false, nil
	}
	return row.payment, row.response, row.hash, true, nil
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

func (r *fakePurchaseRepo) MarkUnknown(ctx context.Context, owner, id string, payer, txHash *string, _ time.Time) (Payment, error) {
	if err := ctx.Err(); err != nil {
		return Payment{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.byID[id]
	if !ok || row.payment.AgentID != owner || row.payment.State != StatePending {
		return Payment{}, ErrNotFound
	}
	row.payment.State = StateUnknown
	row.payment.Payer, row.payment.TxHash = payer, txHash
	r.byID[id] = row
	for key, old := range r.byKey {
		if old.payment.ID == id {
			r.byKey[key] = row
		}
	}
	return row.payment, nil
}

func (r *fakePurchaseRepo) Abort(_ context.Context, owner, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.byID[id]
	if !ok || row.payment.AgentID != owner || row.payment.State != StatePending {
		return ErrNotFound
	}
	delete(r.byID, id)
	for key, existing := range r.byKey {
		if existing.payment.ID == id {
			delete(r.byKey, key)
		}
	}
	return nil
}

func (r *fakePurchaseRepo) Complete(ctx context.Context, owner, id string, state State, response *UpstreamResponse, payer, txHash *string, settledAt *time.Time) (Payment, error) {
	if err := ctx.Err(); err != nil {
		return Payment{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.completeErr != nil {
		return Payment{}, r.completeErr
	}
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

type mutablePurchaseCatalog struct {
	mu      sync.Mutex
	service catalog.Service
	err     error
	calls   int
}

func (c *mutablePurchaseCatalog) List(context.Context) ([]catalog.Service, error) {
	return nil, nil
}

func (c *mutablePurchaseCatalog) Get(_ context.Context, _ string) (catalog.Service, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.service, c.err
}

func (c *mutablePurchaseCatalog) change(err error, price money.Amount) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
	c.service.Price = price
}

func (c *mutablePurchaseCatalog) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func newMutablePurchaseCatalog() *mutablePurchaseCatalog {
	return &mutablePurchaseCatalog{service: catalog.Service{
		ID: serviceID, Price: money.Amount(50000), Network: catalog.NetworkBaseSepolia,
		Asset: "0x036cbd53842c5426634e7929541ec2318f3dcf7e", PayTo: "0x9a1b3c00000000000000000000000000000077e0",
	}}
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

type blockedProcessor struct {
	started chan struct{}
	finish  chan struct{}
}

func (p blockedProcessor) Process(context.Context, Payment, json.RawMessage) (Outcome, error) {
	close(p.started)
	<-p.finish
	return Outcome{State: StateUnknown}, nil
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
	processor := &countingProcessor{outcome: Outcome{State: StateUnknown}, err: errors.New("facilitator timeout")}
	rt := purchaseRouter(t, processor)
	rec := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "research-3", validBody)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"state":"UNKNOWN"`) {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
}

func TestPreSubmissionFailureReleasesIdempotencyClaim(t *testing.T) {
	repo := newFakePurchaseRepo()
	processor := &countingProcessor{err: errors.New("could not fetch payment challenge")}
	service := NewService(repo, fakePurchaseCatalog{}, processor, clock.NewFake(time.Unix(1_700_000_000, 0)), rand.Reader)
	request := Request{ServiceID: serviceID}
	if _, _, _, err := service.Create(context.Background(), agentID, "retry-same-key", request); err == nil {
		t.Fatal("pre-submission failure returned no error")
	}
	if _, _, _, found, err := repo.FindByKey(context.Background(), agentID, "retry-same-key"); err != nil || found {
		t.Fatalf("pre-submission failure left idempotency claim: found=%v err=%v", found, err)
	}
	processor.err = nil
	processor.outcome = Outcome{State: StateSettled}
	payment, _, replayed, err := service.Create(context.Background(), agentID, "retry-same-key", request)
	if err != nil || replayed || payment.State != StateSettled {
		t.Fatalf("retry = state %s replayed=%v err=%v", payment.State, replayed, err)
	}
	if got := processor.callCount(); got != 2 {
		t.Fatalf("processor calls = %d, want two attempts", got)
	}
}

func TestUnknownPurchasePersistsKnownSettlementDetails(t *testing.T) {
	payer, txHash := "0x1111111111111111111111111111111111111111", "0x"+strings.Repeat("ab", 32)
	processor := &countingProcessor{outcome: Outcome{State: StateUnknown, Payer: &payer, TxHash: &txHash}}
	repo := newFakePurchaseRepo()
	service := NewService(repo, fakePurchaseCatalog{}, processor, clock.NewFake(time.Unix(1_700_000_000, 0)), rand.Reader)
	payment, _, _, err := service.Create(context.Background(), agentID, "unknown-hash", Request{ServiceID: serviceID})
	if err != nil || payment.State != StateUnknown || payment.Payer == nil || *payment.Payer != payer || payment.TxHash == nil || *payment.TxHash != txHash {
		t.Fatalf("unknown payment = %+v err=%v", payment, err)
	}
}

func TestConfirmedSettlementRemainsSettledWithoutReadableResponse(t *testing.T) {
	payer, txHash := "0x1111111111111111111111111111111111111111", "0x"+strings.Repeat("ab", 32)
	processor := &countingProcessor{outcome: Outcome{State: StateSettled, Payer: &payer, TxHash: &txHash}}
	service := NewService(newFakePurchaseRepo(), fakePurchaseCatalog{}, processor,
		clock.NewFake(time.Unix(1_700_000_000, 0)), rand.Reader)
	payment, response, _, err := service.Create(context.Background(), agentID, "settled-no-body", Request{ServiceID: serviceID})
	if err != nil || response != nil || payment.State != StateSettled || payment.Payer == nil || *payment.Payer != payer ||
		payment.TxHash == nil || *payment.TxHash != txHash {
		t.Fatalf("purchase = %+v response=%+v err=%v", payment, response, err)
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
		if rec.Code == http.StatusConflict {
			if rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "request_in_progress") {
				t.Errorf("in-flight replay lacks conflict retry guidance: headers=%v body=%s", rec.Header(), rec.Body)
			}
			continue
		}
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

func TestInflightReplayConflictsThenUnknownReplayReturnsAccepted(t *testing.T) {
	processor := blockedProcessor{started: make(chan struct{}), finish: make(chan struct{})}
	rt := purchaseRouter(t, processor)
	firstResponse := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstResponse <- purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "blocked", validBody)
	}()
	select {
	case <-processor.started:
	case <-time.After(2 * time.Second):
		t.Fatal("processor was not called")
	}
	inflight := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "blocked", validBody)
	if inflight.Code != http.StatusConflict || inflight.Header().Get("Retry-After") == "" || !strings.Contains(inflight.Body.String(), "request_in_progress") {
		t.Fatalf("in-flight replay = %d headers=%v body=%s", inflight.Code, inflight.Header(), inflight.Body)
	}
	close(processor.finish)
	first := <-firstResponse
	if first.Code != http.StatusAccepted || !strings.Contains(first.Body.String(), `"state":"UNKNOWN"`) {
		t.Fatalf("first result = %d %s", first.Code, first.Body)
	}
	unknownReplay := purchaseRequest(rt, http.MethodPost, "/v1/purchases", goodPurchaseKey, "blocked", validBody)
	if unknownReplay.Code != http.StatusAccepted || unknownReplay.Header().Get("Idempotent-Replayed") != "true" ||
		!strings.Contains(unknownReplay.Body.String(), `"state":"UNKNOWN"`) {
		t.Fatalf("unknown replay = %d headers=%v body=%s", unknownReplay.Code, unknownReplay.Header(), unknownReplay.Body)
	}
}

func TestSettlementPersistenceFailureBecomesUnknown(t *testing.T) {
	repo := newFakePurchaseRepo()
	repo.completeErr = errors.New("database acknowledgement lost")
	processor := &countingProcessor{outcome: Outcome{State: StateSettled, Response: &UpstreamResponse{Status: http.StatusOK}}}
	service := NewService(repo, fakePurchaseCatalog{}, processor, clock.NewFake(time.Unix(1_700_000_000, 0)), rand.Reader)
	payment, _, replayed, err := service.Create(context.Background(), agentID, "persist-uncertain", Request{ServiceID: serviceID})
	if err != nil || replayed || payment.State != StateUnknown {
		t.Fatalf("purchase = state %s replayed=%v err=%v; want persisted UNKNOWN", payment.State, replayed, err)
	}
	replayedPayment, _, replayed, err := service.Create(context.Background(), agentID, "persist-uncertain", Request{ServiceID: serviceID})
	if err != nil || !replayed || replayedPayment.ID != payment.ID || replayedPayment.State != StateUnknown {
		t.Fatalf("unknown replay = id=%s state=%s replayed=%v err=%v", replayedPayment.ID, replayedPayment.State, replayed, err)
	}
	if got := processor.callCount(); got != 1 {
		t.Fatalf("processor calls = %d, want one", got)
	}
}

func TestExistingKeyReplaysBeforeCatalogOrMaxAmountRevalidation(t *testing.T) {
	catalogRepo := newMutablePurchaseCatalog()
	repo := newFakePurchaseRepo()
	processor := &countingProcessor{outcome: Outcome{State: StateSettled, Response: &UpstreamResponse{Status: http.StatusOK}}}
	service := NewService(repo, catalogRepo, processor, clock.NewFake(time.Unix(1_700_000_000, 0)), rand.Reader)
	request := Request{ServiceID: serviceID, Request: json.RawMessage(`{"query":{"ticker":"ETH"}}`), MaxAmount: "50000"}
	first, _, replayed, err := service.Create(context.Background(), agentID, "same-key", request)
	if err != nil || replayed || first.State != StateSettled {
		t.Fatalf("first purchase = state %s replayed=%v err=%v", first.State, replayed, err)
	}
	catalogRepo.change(nil, 90000)
	second, _, replayed, err := service.Create(context.Background(), agentID, "same-key", request)
	if err != nil || !replayed || second.ID != first.ID || second.State != StateSettled {
		t.Fatalf("replay = id=%s state=%s replayed=%v err=%v", second.ID, second.State, replayed, err)
	}
	catalogRepo.change(catalog.ErrNotFound, 1)
	third, _, replayed, err := service.Create(context.Background(), agentID, "same-key", request)
	if err != nil || !replayed || third.ID != first.ID || third.State != StateSettled {
		t.Fatalf("replay after catalog removal = id=%s state=%s replayed=%v err=%v", third.ID, third.State, replayed, err)
	}
	if got := catalogRepo.callCount(); got != 1 {
		t.Fatalf("catalog calls = %d, want one; replay should skip catalog and max_amount revalidation", got)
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
