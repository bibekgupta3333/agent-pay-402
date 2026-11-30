//go:build integration

package policyapi_test

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budgetapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestPolicyAdminAndBudgetDailyContext(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	start := time.Date(2026, time.November, 29, 0, 0, 0, 0, time.UTC)
	// The local date is still the previous day. UTC determines both usage and reset.
	clk := clock.NewFake(start.Add(time.Hour).In(time.FixedZone("UTC-05", -5*60*60)))
	const adminToken = "test-admin-policy"
	const agentKey = "apk_test_policy_budget"
	const secondAgentKey = "apk_test_policy_other"
	router := httpapi.NewRouter(httpapi.Deps{
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock: clk,
		Ready: httpapi.NewReadiness(),
		Auth:  httpapi.NewAuthenticator(agent.NewPostgresRepository(pool), config.NewSecret([]byte(adminToken))),
	})
	policyapi.NewHandler(pool, clk).Register(router.Admin)
	budgetapi.NewHandlerWithClock(db, budget.New(ledger.New(pool), clk), idempotency.New(db, clk), clk).Register(router.Agent, router.Admin)

	first := insertAgent(t, pool, "first")
	other := insertAgent(t, pool, "other")
	for id, key := range map[string]string{first: agentKey, other: secondAgentKey} {
		hash := sha256.Sum256([]byte(key))
		if _, err := pool.Exec(ctx, "INSERT INTO agent_api_keys (agent_id, key_hash, prefix) VALUES ($1, $2, 'apk_test_')", id, hash[:]); err != nil {
			t.Fatal(err)
		}
	}
	path := "/v1/admin/agents/" + first + "/policy"
	otherPath := "/v1/admin/agents/" + other + "/policy"
	requirePolicy(t, send(router, "GET", path, adminToken, ""), `{}`, `"1"`)
	requireProblem(t, send(router, "GET", path, agentKey, ""), 401, httpapi.CodeUnauthenticated)
	requireProblem(t, send(router, "PUT", path, agentKey, `{}`), 401, httpapi.CodeUnauthenticated)
	requireProblem(t, send(router, "GET", "/v1/admin/agents/bad/policy", adminToken, ""), 404, httpapi.CodeNotFound)
	missing := "/v1/admin/agents/0193a0c4-0000-7000-8000-000000000001/policy"
	requireProblem(t, send(router, "GET", missing, adminToken, ""), 404, httpapi.CodeNotFound)
	requireProblem(t, send(router, "PUT", missing, adminToken, `{}`), 404, httpapi.CodeNotFound)

	const capped = `{"per_purchase_max":"100","daily_limit":"300"}`
	for _, body := range []string{
		`null`, `{"per_tx_max":"1"}`, `{"daily_limit":-1}`, `{"daily_limit":"-1"}`,
		`{"daily_limit":"1","daily_limit":"2"}`, `{}{}`,
	} {
		requireProblem(t, send(router, "PUT", path, adminToken, body), 400, httpapi.CodeInvalidRequest)
	}
	requireProblem(t, send(router, "PUT", path, adminToken, strings.Repeat(" ", 1<<20)+capped), 413, httpapi.CodePayloadTooLarge)
	requirePolicy(t, send(router, "PUT", path, adminToken, capped), capped, `"2"`)
	requirePolicy(t, send(router, "GET", path, adminToken, ""), capped, `"2"`)
	requirePolicy(t, send(router, "GET", otherPath, adminToken, ""), `{}`, `"1"`)
	record, err := policyapi.Read(ctx, pool, first)
	if err != nil || !record.UpdatedAt.Equal(clk.Now()) {
		t.Fatalf("updated_at = %v, err = %v", record.UpdatedAt, err)
	}

	insertPayment(t, pool, first, "day-start", "SETTLED", 30, start)
	insertPayment(t, pool, first, "hold", "RESERVED", 40, start.Add(time.Minute))
	insertPayment(t, pool, first, "unknown", "UNKNOWN", 50, start.Add(time.Minute))
	insertPayment(t, pool, first, "failed", "FAILED", 100, start)
	insertPayment(t, pool, first, "denied", "DENIED", 100, start)
	insertPayment(t, pool, first, "yesterday", "SETTLED", 100, start.Add(-time.Microsecond))
	insertPayment(t, pool, first, "tomorrow", "RESERVED", 100, start.AddDate(0, 0, 1))
	insertPayment(t, pool, other, "other", "SETTLED", 100, start)
	requireDaily(t, send(router, "GET", "/v1/budget?agent_id="+other, agentKey, ""), first,
		`{"limit":"300","used":"120","resets_at":"2026-11-30T00:00:00Z"}`)
	requireDaily(t, send(router, "GET", "/v1/budget", secondAgentKey, ""), other, "null")

	requirePolicy(t, send(router, "PUT", path, adminToken, `{"per_purchase_max":null,"daily_limit":"0"}`),
		`{"daily_limit":"0"}`, `"3"`)
	requireDaily(t, send(router, "GET", "/v1/budget", agentKey, ""), first,
		`{"limit":"0","used":"120","resets_at":"2026-11-30T00:00:00Z"}`)
	requirePolicy(t, send(router, "PUT", path, adminToken, `{"daily_limit":null}`), `{}`, `"4"`)
	requireDaily(t, send(router, "GET", "/v1/budget", agentKey, ""), first, "null")
}

func TestEvaluateReadsPolicyStatusAndUsageWithinCallerTx(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)
	agentID := insertAgent(t, pool, "policy-evaluation")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	at := time.Date(2026, time.November, 29, 14, 0, 0, 0, time.UTC)
	perPurchase, daily := money.Amount(100), money.Amount(200)
	if _, err := policyapi.Replace(ctx, tx, agentID, policy.Policy{PerPurchaseMax: &perPurchase, DailyLimit: &daily}, at); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"RESERVED", "SIGNED", "SUBMITTED", "UNKNOWN", "SETTLED"} {
		insertPayment(t, tx, agentID, state, state, 30, at)
	}
	insertPayment(t, tx, agentID, "current", "CREATED", 50, at)
	for _, tt := range []struct {
		amount money.Amount
		want   policy.Decision
	}{
		{50, policy.Decision{Allowed: true}},
		{51, policy.Decision{Reason: policy.ReasonDailyLimit}},
		{101, policy.Decision{Reason: policy.ReasonPerPurchaseMax}},
	} {
		got, err := policyapi.Evaluate(ctx, tx, agentID, tt.amount, at)
		if err != nil || got != tt.want {
			t.Fatalf("evaluate %d = %+v, want %+v, err = %v", tt.amount, got, tt.want, err)
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE agents SET status = 'paused' WHERE id = $1", agentID); err != nil {
		t.Fatal(err)
	}
	decision, err := policyapi.Evaluate(ctx, tx, agentID, 101, at)
	if err != nil || decision != (policy.Decision{Reason: policy.ReasonAgentPaused}) {
		t.Fatalf("evaluate paused = %+v, err = %v", decision, err)
	}
	var journalEntries int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM journal_entries").Scan(&journalEntries); err != nil || journalEntries != 0 {
		t.Fatalf("evaluation wrote %d journal entries, err = %v", journalEntries, err)
	}
}

func insertAgent(t *testing.T, q policyapi.Querier, name string) string {
	t.Helper()
	var id string
	if err := q.QueryRow(t.Context(), "INSERT INTO agents (name) VALUES ($1) RETURNING id::text", name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertPayment(t *testing.T, q policyapi.Querier, agentID, key, state string, amount money.Amount, created time.Time) {
	t.Helper()
	const query = `
INSERT INTO payments (agent_id, service_id, idempotency_key, state, request, amount,
                      network, asset, pay_to, payer, nonce, signed_payload, valid_before, created_at)
VALUES ($1, '0193a0b1-1111-7000-8000-000000000001', $2, $3, '{}', $4,
        'eip155:84532', '', '', '', sha256(convert_to(($1::uuid)::text || $2::text, 'UTF8')), '{}',
        $5::timestamptz + interval '1 minute', $5)
RETURNING id::text`
	var id string
	if err := q.QueryRow(t.Context(), query, agentID, key, state, amount, created).Scan(&id); err != nil {
		t.Fatalf("insert %s payment: %v", state, err)
	}
}

func send(r http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func requirePolicy(t *testing.T, rec *httptest.ResponseRecorder, body, etag string) {
	t.Helper()
	if rec.Code != 200 || rec.Body.String() != body || rec.Header().Get("ETag") != etag {
		t.Fatalf("want 200 body=%s ETag=%s, got %d %s %v", body, etag, rec.Code, rec.Body, rec.Header())
	}
}

func requireProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code httpapi.Code) {
	t.Helper()
	var problem httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil ||
		rec.Code != status || problem.Status != status || problem.Code != code ||
		rec.Header().Get("Content-Type") != httpapi.ProblemContentType {
		t.Fatalf("want %d %s, got %d %s %v", status, code, rec.Code, rec.Body, err)
	}
}

func requireDaily(t *testing.T, rec *httptest.ResponseRecorder, agentID, daily string) {
	t.Helper()
	var body struct {
		AgentID string          `json:"agent_id"`
		Daily   json.RawMessage `json:"daily"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 ||
		body.AgentID != agentID || string(body.Daily) != daily {
		t.Fatalf("want 200 agent=%s daily=%s, got %d %s %v", agentID, daily, rec.Code, rec.Body, err)
	}
}
