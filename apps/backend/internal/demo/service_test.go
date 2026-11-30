package demo

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

const (
	adminToken  = "demo-test-admin"
	demoPath    = "/v1/admin/demo"
	testAgentID = "0193a0c4-0000-7000-8000-000000000001"
)

func TestCompareOutcomes(t *testing.T) {
	checks := Compare([]Expectation{
		{"exact", "03", "INV-4"}, {"different", "3", ""}, {"missing", "", ""},
	}, map[string]string{"exact": "03", "different": "03"})
	if len(checks) != 3 || !checks[0].Passed || checks[1].Passed || checks[2].Passed ||
		checks[0].Invariant == nil || *checks[0].Invariant != "INV-4" || checks[1].Invariant != nil ||
		checks[2].Actual != "missing" {
		t.Fatalf("checks = %+v", checks)
	}
}

func TestDemoModeOffByDefault(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL":         "postgresql://localhost/agentpay",
		"AGENTPAY_ADMIN_TOKEN": adminToken,
		"AGENTPAY_MASTER_KEY":  base64.StdEncoding.EncodeToString(make([]byte, config.MasterKeySize)),
	}
	cfg, err := config.Load(func(key string) (string, bool) { value, ok := env[key]; return value, ok })
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg.DemoMode, nil, nil, nil, nil)
	if err != nil || s != nil {
		t.Fatalf("unset DEMO_MODE created demo service: %v %v", s, err)
	}
	r := demoRouter(clock.System{}, noAgentKeys{})
	s.Register(r.Admin)
	for _, path := range []string{"/reset", "/scenarios/research-agent"} {
		requireProblem(t, post(r, demoPath+path, adminToken), 404, httpapi.CodeNotFound)
	}
}

func TestDemoHTTPGuardsAndFailedChecks(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC))
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var once bool // Only the serialized backend reset accesses this.
	b := fakeBackend{reset: func(ctx context.Context) error {
		if !once {
			once = true
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}}
	s, err := New(true, b, failingBuyer{}, clk, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := demoRouter(clk, noAgentKeys{})
	s.Register(r.Admin)
	requireProblem(t, post(r, demoPath+"/reset", ""), 401, httpapi.CodeUnauthenticated)
	requireProblem(t, post(r, demoPath+"/scenarios/settlement-timeout", adminToken), 404, httpapi.CodeNotFound)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, demoPath+"/reset", nil).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		done <- rec
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("reset did not start")
	}
	requireProblem(t, post(r, demoPath+"/reset", adminToken), 409, httpapi.CodeDemoInProgress)
	requireProblem(t, post(r, demoPath+"/scenarios/research-agent", adminToken), 409, httpapi.CodeDemoInProgress)
	cancel()
	requireProblem(t, <-done, 500, httpapi.CodeInternal)

	rec := post(r, demoPath+"/scenarios/research-agent", adminToken)
	run := decode[Run](t, rec)
	if run.Passed || len(run.Checks) == 0 || strings.Contains(rec.Body.String(), "apk_test_") {
		t.Fatalf("unexpected failed run response: %s", rec.Body)
	}
}

type fakeBackend struct {
	reset func(context.Context) error
}

func (f fakeBackend) Reset(ctx context.Context, name, _ string, _ money.Amount) (agent.Created, error) {
	if err := f.reset(ctx); err != nil {
		return agent.Created{}, err
	}
	return agent.Created{
		Agent:  agent.Agent{ID: testAgentID, Name: name, Status: agent.StatusActive},
		APIKey: agent.NewAPIKey([agent.KeyRandomBytes]byte{1}),
	}, nil
}

func (fakeBackend) Observe(context.Context, string) (Observation, error) {
	return Observation{Audit: map[string]int{}}, nil
}

type failingBuyer struct{}

func (failingBuyer) Purchase(context.Context, agent.APIKey, string, string) (PurchaseResult, error) {
	return PurchaseResult{Status: 500, Code: httpapi.CodeInternal}, nil
}

type noAgentKeys struct{}

func (noAgentKeys) LookupByKeyHash(context.Context, [32]byte) (httpapi.AgentPrincipal, error) {
	return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
}

func demoRouter(clk clock.Clock, keys httpapi.AgentKeyLookup) *httpapi.Router {
	return httpapi.NewRouter(httpapi.Deps{
		Log: slog.New(slog.DiscardHandler), Clock: clk, Ready: httpapi.NewReadiness(),
		Auth: httpapi.NewAuthenticator(keys, config.NewSecret([]byte(adminToken))),
	})
}

func post(r http.Handler, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 {
		t.Fatalf("want 200 valid JSON, got %d %s (%v)", rec.Code, rec.Body, err)
	}
	return result
}

func requireProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code httpapi.Code) {
	t.Helper()
	var p httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != status ||
		p.Code != code || p.Status != status || rec.Header().Get("Content-Type") != httpapi.ProblemContentType {
		t.Fatalf("want %d %s, got %d %s (%v)", status, code, rec.Code, rec.Body, err)
	}
}
