//go:build integration

package budgetapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestBudgetFundAndReplay(t *testing.T) {
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	clk := clock.NewFake(time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC))
	journal := ledger.New(pool)
	keys := idempotency.New(db, clk)
	r := budgetRouter(NewHandler(db, budget.New(journal, clk), keys), agent.NewPostgresRepository(pool), clk)

	const otherID = "0193a0c4-0000-7000-8000-000000000002"
	const otherPath = "/v1/admin/agents/" + otherID + "/fund"
	const firstKey, otherKey = "apk_test_budget_first", "apk_test_budget_other"
	createBudgetAgent(t, pool, goodAgentID, "first", firstKey, "active")
	createBudgetAgent(t, pool, otherID, "other", otherKey, "paused")

	requireBudget(t, request(r, http.MethodGet, "/v1/budget", firstKey, ""), goodAgentID, "active", 0, 0, 0, 0)
	requireProblem(t, request(r, http.MethodPost, fundPath, firstKey, `{"amount":"50000"}`, "top-up"),
		http.StatusUnauthorized, httpapi.CodeUnauthenticated)
	original := request(r, http.MethodPost, fundPath, adminToken, `{"amount":"50000"}`, "top-up")
	requireBudget(t, original, goodAgentID, "active", 50000, 0, 0, 50000)

	// A new top-up changes the live budget, but the original key still replays its exact snapshot.
	requireBudget(t, request(r, http.MethodPost, fundPath, adminToken, `{"amount":"10000"}`, "second-top-up"),
		goodAgentID, "active", 60000, 0, 0, 60000)
	replay := request(r, http.MethodPost, fundPath, adminToken, ` { "amount": "50000" } `, "top-up")
	if replay.Code != original.Code || replay.Body.String() != original.Body.String() ||
		replay.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay did not match original: %d %s %v", replay.Code, replay.Body, replay.Header())
	}
	requireProblem(t, request(r, http.MethodPost, fundPath, adminToken, `{"amount":"3"}`, "top-up"),
		http.StatusConflict, httpapi.CodeIdempotencyConflict)
	claim, err := keys.Begin(t.Context(), goodAgentID, "purchase/top-up", idempotency.HashRequest("POST", "/v1/purchases", []byte("{}")))
	if err != nil || claim.LeaseToken == "" {
		t.Fatalf("could not reuse key in the purchase scope: %v", err)
	}

	// An identical key for a different agent starts a separate operation.
	requireBudget(t, request(r, http.MethodPost, otherPath, adminToken, `{"amount":"20000"}`, "top-up"),
		otherID, "paused", 20000, 0, 0, 20000)
	requireBudget(t, request(r, http.MethodGet, "/v1/budget?agent_id="+otherID, firstKey, ""),
		goodAgentID, "active", 60000, 0, 0, 60000)
	requireBudget(t, request(r, http.MethodGet, "/v1/budget", otherKey, ""),
		otherID, "paused", 20000, 0, 0, 20000)

	requireLedgerBalance(t, journal, "agent:"+goodAgentID+":available", 60000)
	requireLedgerBalance(t, journal, "agent:"+otherID+":available", 20000)
	requireLedgerBalance(t, journal, "treasury", -80000)
	var entries int
	if err := pool.QueryRow(t.Context(), "SELECT COUNT(*) FROM journal_entries WHERE kind = 'fund'").Scan(&entries); err != nil || entries != 3 {
		t.Fatalf("fund entries = %d, want 3, err = %v", entries, err)
	}
	// Exercise the GET projection with both nonzero counters.
	if _, err := pool.Exec(t.Context(), "UPDATE budgets SET reserved = 5000, spent = 7000 WHERE agent_id = $1", goodAgentID); err != nil {
		t.Fatal(err)
	}
	requireBudget(t, request(r, http.MethodGet, "/v1/budget", firstKey, ""),
		goodAgentID, "active", 60000, 5000, 7000, 48000)

	const missing = "/v1/admin/agents/0193a0c4-0000-7000-8000-000000000003/fund"
	requireProblem(t, request(r, http.MethodPost, missing, adminToken, `{"amount":"1"}`, "top-up"),
		http.StatusNotFound, httpapi.CodeNotFound)
}

func TestBudgetFundRollsBackOnCompletionError(t *testing.T) {
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	clk := clock.NewFake(time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC))
	journal := ledger.New(pool)
	budgets := budget.New(journal, clk)
	keys := idempotency.New(db, clk)
	lookup := agent.NewPostgresRepository(pool)
	const agentKey = "apk_test_budget_retry"
	createBudgetAgent(t, pool, goodAgentID, "retry", agentKey, "active")

	failing := budgetRouter(NewHandler(db, budgets, failCompletion{keys}), lookup, clk)
	r := budgetRouter(NewHandler(db, budgets, keys), lookup, clk)
	const payload = `{"amount":"50000"}`
	requireProblem(t, request(failing, http.MethodPost, fundPath, adminToken, payload, "retry"),
		http.StatusInternalServerError, httpapi.CodeInternal)
	requireBudget(t, request(r, http.MethodGet, "/v1/budget", agentKey, ""), goodAgentID, "active", 0, 0, 0, 0)
	requireLedgerBalance(t, journal, "agent:"+goodAgentID+":available", 0)
	requireLedgerBalance(t, journal, "treasury", 0)

	pending := request(r, http.MethodPost, fundPath, adminToken, payload, "retry")
	requireProblem(t, pending, http.StatusConflict, httpapi.CodeRequestInProgress)
	if got := pending.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
	clk.Advance(time.Minute)
	requireBudget(t, request(r, http.MethodPost, fundPath, adminToken, payload, "retry"),
		goodAgentID, "active", 50000, 0, 0, 50000)
	requireLedgerBalance(t, journal, "agent:"+goodAgentID+":available", 50000)
	requireLedgerBalance(t, journal, "treasury", -50000)
}

type failCompletion struct{ *idempotency.Repository }

func (f failCompletion) Complete(ctx context.Context, tx pgx.Tx, agentID, key, token string, response idempotency.Response) error {
	if err := f.Repository.Complete(ctx, tx, agentID, key, token, response); err != nil {
		return err
	}
	return errors.New("planted completion failure")
}

func createBudgetAgent(t *testing.T, db *pgxpool.Pool, id, name, key, status string) {
	t.Helper()
	if _, err := db.Exec(t.Context(), "INSERT INTO agents (id, name, status) VALUES ($1, $2, $3)", id, name, status); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(key))
	if _, err := db.Exec(t.Context(), "INSERT INTO agent_api_keys (agent_id, key_hash, prefix) VALUES ($1, $2, 'apk_test_')", id, hash[:]); err != nil {
		t.Fatal(err)
	}
}

func requireBudget(t *testing.T, rec *httptest.ResponseRecorder, id, status string, limit, reserved, spent, available money.Amount) {
	t.Helper()
	want := fmt.Sprintf(`{"agent_id":%q,"status":%q,"limit":%q,"reserved":%q,"spent":%q,"available":%q,"daily":null}`,
		id, status, limit.String(), reserved.String(), spent.String(), available.String())
	if rec.Code != http.StatusOK || rec.Body.String() != want || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("want 200 %s, got %d %s", want, rec.Code, rec.Body)
	}
}

func requireLedgerBalance(t *testing.T, journal *ledger.Ledger, account string, want money.Amount) {
	t.Helper()
	got, err := journal.Balance(t.Context(), account)
	if err != nil || got != want {
		t.Fatalf("balance(%q) = %v, want %v, err = %v", account, got, want, err)
	}
}
