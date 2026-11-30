package budgetapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

const (
	adminToken  = "test-admin-token"
	goodAgentID = "0193a0c4-0000-7000-8000-000000000001"
	fundPath    = "/v1/admin/agents/" + goodAgentID + "/fund"
)

type noAgentKeys struct{}

func (noAgentKeys) LookupByKeyHash(context.Context, [32]byte) (httpapi.AgentPrincipal, error) {
	return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
}

func budgetRouter(h *Handler, lookup httpapi.AgentKeyLookup, clk clock.Clock) *httpapi.Router {
	r := httpapi.NewRouter(httpapi.Deps{
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock: clk,
		Ready: httpapi.NewReadiness(),
		Auth:  httpapi.NewAuthenticator(lookup, config.NewSecret([]byte(adminToken))),
	})
	h.Register(r.Agent, r.Admin)
	return r
}

func request(r http.Handler, method, path, token, body string, keys ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, key := range keys {
		req.Header.Add("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func requireProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code httpapi.Code) {
	t.Helper()
	var p httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("parse problem: %v (%s)", err, rec.Body)
	}
	if rec.Code != status || p.Status != status || p.Code != code ||
		rec.Header().Get("Content-Type") != httpapi.ProblemContentType ||
		p.Type != httpapi.ProblemTypeBase+string(code) || p.RequestID == "" || p.Instance == "" {
		t.Fatalf("want %d %s problem, got %d %+v", status, code, rec.Code, p)
	}
}

func TestBudgetHTTPValidation(t *testing.T) {
	r := budgetRouter(&Handler{}, noAgentKeys{}, clock.System{})
	for _, tt := range []struct {
		name, method, path, token, body string
		keys                            []string
		status                          int
		code                            httpapi.Code
	}{
		{"budget no auth", "GET", "/v1/budget", "", "", nil, 401, httpapi.CodeUnauthenticated},
		{"budget admin token", "GET", "/v1/budget", adminToken, "", nil, 403, httpapi.CodeForbidden},
		{"fund wrong token", "POST", fundPath, "apk_test_agent", `{"amount":"1"}`, []string{"fund"}, 401, httpapi.CodeUnauthenticated},
		{"bad agent ID", "POST", "/v1/admin/agents/bad/fund", adminToken, "", nil, 404, httpapi.CodeNotFound},
		{"no key", "POST", fundPath, adminToken, `{"amount":"1"}`, nil, 400, httpapi.CodeIdempotencyKeyRequired},
		{"empty key", "POST", fundPath, adminToken, `{"amount":"1"}`, []string{""}, 400, httpapi.CodeIdempotencyKeyRequired},
		{"duplicate keys", "POST", fundPath, adminToken, `{"amount":"1"}`, []string{"fund", "other"}, 400, httpapi.CodeInvalidRequest},
		{"long key", "POST", fundPath, adminToken, `{"amount":"1"}`, []string{strings.Repeat("k", 129)}, 400, httpapi.CodeInvalidRequest},
		{"non-ASCII key", "POST", fundPath, adminToken, `{"amount":"1"}`, []string{"fundé"}, 400, httpapi.CodeInvalidRequest},
		{"large body", "POST", fundPath, adminToken, `{"amount":"1"}` + strings.Repeat(" ", maxRequestBytes), []string{"fund"}, 413, httpapi.CodePayloadTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := request(r, tt.method, tt.path, tt.token, tt.body, tt.keys...)
			requireProblem(t, rec, tt.status, tt.code)
			if tt.status == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatal("missing bearer challenge")
			}
		})
	}

	for _, body := range []string{
		"", "null", "{}", `{"amount":null}`, `{"amount":1}`, `{"amount":"0"}`,
		`{"amount":"-1"}`, `{"amount":"01"}`, `{"amount":"1.5"}`,
		`{"amount":"1000000000000000000"}`, `{"amount":"1","amount":"2"}`,
		`{"Amount":"1"}`, `{"amount":"1","agent_id":"other"}`, `{"amount":"1"}{}`,
	} {
		t.Run(body, func(t *testing.T) {
			rec := request(r, http.MethodPost, fundPath, adminToken, body, "fund")
			requireProblem(t, rec, http.StatusBadRequest, httpapi.CodeInvalidRequest)
		})
	}
}
