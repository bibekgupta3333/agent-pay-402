//go:build integration

package demo

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ratelimit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestDemoResearchAgent(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	var other string
	if err := f.db.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('demo-operator') RETURNING id::text").Scan(&other); err != nil {
		t.Fatal(err)
	}
	start := post(f.router, demoPath+"/reset", adminToken)
	reset := decode[ResetResult](t, start)
	if reset.PreviousAgentID != nil || reset.Agent.Status != "active" || !strings.HasPrefix(reset.Agent.Name, "demo-") ||
		reset.Budget != (Budget{Limit: resetBudget, Available: resetBudget}) ||
		reset.Policy != (PolicyView{PerTxMax: perPurchaseMax, DailyLimit: dailyLimit}) || strings.Contains(start.Body.String(), "apk_test_") {
		t.Fatalf("invalid reset response: %s", start.Body)
	}
	next := decode[ResetResult](t, post(f.router, demoPath+"/reset", adminToken))
	if next.PreviousAgentID == nil || *next.PreviousAgentID != reset.Agent.ID || reset.Agent.ID == next.Agent.ID {
		t.Fatalf("next reset did not rotate the previous agent: %+v", next)
	}
	f.requireStatus(t, reset.Agent.ID, "paused")
	f.requireStatus(t, other, "active")
	run := f.run(t, ResearchAgent)
	if f.gateway.submits.Load() != 3 || run.AgentID == next.Agent.ID || len(run.Steps) != 5 {
		t.Fatalf("research effects: %d submits, %+v", f.gateway.submits.Load(), run)
	}
	f.requireStatus(t, next.Agent.ID, "paused")
	f.requireStatus(t, run.AgentID, "active")
	p, err := policyapi.Read(ctx, f.db, run.AgentID)
	if err != nil || p.Rules.PerPurchaseMax == nil || *p.Rules.PerPurchaseMax != perPurchaseMax ||
		p.Rules.DailyLimit == nil || *p.Rules.DailyLimit != dailyLimit {
		t.Fatalf("stored demo policy: %+v, %v", p, err)
	}
	if _, err := f.backend.Reset(ctx, "demo-bad-funding", run.AgentID, 0); err == nil {
		t.Fatal("invalid funding was accepted")
	}
	f.requireStatus(t, run.AgentID, "active")
	var exists bool
	if err := f.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM agents WHERE name = 'demo-bad-funding')").Scan(&exists); err != nil || exists {
		t.Fatalf("failed reset left an agent behind: exists=%t err=%v", exists, err)
	}
}

func TestDemoDuplicateRetry(t *testing.T) {
	f := newFixture(t)
	f.run(t, DuplicateRetry)
	if got := f.gateway.submits.Load(); got != 1 {
		t.Fatalf("duplicate retry submitted %d times", got)
	}
}

func TestDemoConcurrentBurst(t *testing.T) {
	f := newFixture(t)
	f.run(t, ConcurrentBurst)
	if got := f.gateway.submits.Load(); got != 4 {
		t.Fatalf("concurrent burst submitted %d times", got)
	}
	result, err := f.limiter.Allow(t.Context(), "unrelated-operator", f.clock.Now(), ratelimit.Limits{Rate: 1, Burst: 1})
	if err != nil || result.Limit != 1 {
		t.Fatalf("raised burst for unrelated agent: %+v %v", result, err)
	}
}

type fixture struct {
	router  *httpapi.Router
	db      *pgxpool.Pool
	backend *PostgresBackend
	gateway *fixtureGateway
	clock   clock.Clock
	limiter ratelimit.Limiter
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	clk := clock.System{}
	journal := ledger.New(pool)
	budgets := budget.New(journal, clk)
	agents := agent.NewPostgresRepository(pool)
	backend, err := NewPostgresBackend(db, budgets, agent.ServiceDeps{
		Repo: agents, MasterKey: config.NewSecret(make([]byte, config.MasterKeySize)), Clock: clk, Rand: rand.Reader,
	})
	if err != nil {
		t.Fatal(err)
	}
	keys := idempotency.New(db, clk)
	writer := purchase.NewFinancialPostgres(pool, budgets, keys).WithPolicy(func(ctx context.Context, tx pgx.Tx, id string, amount money.Amount) (policy.Decision, error) {
		return policyapi.Evaluate(ctx, tx, id, amount, clk.Now())
	})
	gateway := &fixtureGateway{clock: clk}
	purchases := purchase.NewFinancialService(writer, keys, purchase.NewPostgresRepository(pool), catalog.NewPostgresRepository(pool), gateway, clk, rand.Reader)
	router := demoRouter(clk, agents)
	server := httptest.NewUnstartedServer(router)
	t.Cleanup(server.Close)
	client := &http.Client{Timeout: 15 * time.Second}
	buyer, err := NewHTTPBuyer("http://"+server.Listener.Addr().String(), client)
	if err != nil {
		t.Fatal(err)
	}
	demo, err := New(true, backend, buyer, clk, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	demo.Register(router.Admin)
	limiter := demo.WithDemoBurst(&ratelimit.Memory{})
	purchase.NewHandler(purchases).Register(router.Agent, func(c *gin.Context) {
		principal, _ := httpapi.PrincipalFrom(c)
		decision, err := limiter.Allow(c.Request.Context(), principal.AgentID, clk.Now(), ratelimit.Limits{Rate: 1, Burst: 1})
		if err != nil {
			httpapi.Abort(c, httpapi.Internal(err))
			return
		}
		if !decision.Allowed {
			httpapi.Abort(c, httpapi.NewError(httpapi.CodeRateLimited, "fixture limiter denied purchase"))
			return
		}
		c.Next()
	})
	server.Start()
	return fixture{router, pool, backend, gateway, clk, limiter}
}

func (f fixture) run(t *testing.T, name string) Run {
	t.Helper()
	rec := post(f.router, demoPath+"/scenarios/"+name, adminToken)
	run := decode[Run](t, rec)
	if !run.Passed || run.Scenario != name || run.AgentID == "" || len(run.Checks) < 6 || strings.Contains(rec.Body.String(), "apk_test_") {
		t.Fatalf("scenario %s failed: %s", name, rec.Body)
	}
	for _, check := range run.Checks {
		if !check.Passed {
			t.Fatalf("false check in passing run: %+v", check)
		}
	}
	return run
}

func (f fixture) requireStatus(t *testing.T, id, want string) {
	t.Helper()
	var status string
	if err := f.db.QueryRow(t.Context(), "SELECT status FROM agents WHERE id = $1", id).Scan(&status); err != nil || status != want {
		t.Fatalf("agent %s status = %q, want %q (%v)", id, status, want, err)
	}
}

type fixtureGateway struct {
	clock   clock.Clock
	nonce   atomic.Uint64
	submits atomic.Int64
}

func (g *fixtureGateway) Prepare(_ context.Context, p purchase.Payment, _ json.RawMessage) (purchase.PreparedAuthorization, error) {
	var nonce [32]byte
	binary.BigEndian.PutUint64(nonce[:8], g.nonce.Add(1))
	now := g.clock.Now().Unix()
	return purchase.PreparedAuthorization{Authorization: evm.Authorization{
		From: common.HexToAddress("0x0000000000000000000000000000000000000001"),
		To:   common.HexToAddress(p.PayTo), Value: p.Amount, ValidAfter: now - 1, ValidBefore: now + 180, Nonce: nonce,
	}}, nil
}

func (*fixtureGateway) Sign(context.Context, purchase.Payment, purchase.PreparedAuthorization) (string, error) {
	return "fixture-sandbox-signature", nil
}

func (g *fixtureGateway) PrepareSubmission(_ context.Context, p purchase.Payment, _ json.RawMessage, _ string) (func() (purchase.Outcome, error), error) {
	return func() (purchase.Outcome, error) {
		n := g.submits.Add(1)
		hash := fmt.Sprintf("0x%064x", n)
		return purchase.Outcome{State: purchase.StateSettled, Payer: p.Payer, TxHash: &hash,
			Response: &purchase.UpstreamResponse{Status: 200, Body: json.RawMessage(`{"sandbox":true}`)}}, nil
	}, nil
}
