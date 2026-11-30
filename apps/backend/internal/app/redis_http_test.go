package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/cache"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ratelimit"
)

const (
	testServiceID = "0193a0b1-1111-7000-8000-000000000001"
	testAgentID   = "0193a0b1-1111-7000-8000-000000000002"
	agentAuth     = "Bearer apk_test_agent"
)

func TestRateLimited429NoPaymentRow(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	repo := &countingPurchaseRepo{}
	api := redisHTTPTestAPI(t, clk, &countingCatalog{}, repo, &ratelimit.Memory{}, nil, &bytes.Buffer{})
	if rec := postPurchase(t, api, "Bearer unknown", "unauthenticated"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown key: %d %s", rec.Code, rec.Body)
	}
	if rec := postPurchase(t, api, agentAuth, "first"); rec.Code != http.StatusAccepted ||
		rec.Header().Get("RateLimit-Limit") != "1" || rec.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatalf("first purchase: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}

	// A second API key for the same agent shares the bucket.
	rec := postPurchase(t, api, "Bearer apk_test_rotated", "second")
	var problem httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Content-Type") != httpapi.ProblemContentType ||
		problem.Code != httpapi.CodeRateLimited || rec.Header().Get("Retry-After") != "1" ||
		rec.Header().Get("RateLimit-Reset") != "1" || rec.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatalf("denied purchase: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if repo.keyReads != 1 || repo.creates != 1 {
		t.Fatalf("after 429: idempotency reads = %d, payment creates = %d, want one each", repo.keyReads, repo.creates)
	}
	if rec := call(api, "/v1/purchases/"+repo.payment.ID, agentAuth); rec.Code != http.StatusAccepted ||
		rec.Header().Get("RateLimit-Limit") != "" {
		t.Fatalf("GET purchase: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if rec := call(api, "/v1/admin/services", "Bearer admin-secret"); rec.Code != http.StatusOK ||
		rec.Header().Get("RateLimit-Limit") != "" {
		t.Fatalf("admin route: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	clk.Advance(500 * time.Millisecond)
	if rec := postPurchase(t, api, agentAuth, "second"); rec.Code != http.StatusAccepted || repo.creates != 2 {
		t.Fatalf("retry after refill: %d %s, payment creates = %d", rec.Code, rec.Body, repo.creates)
	}
}

func TestLimiterFailsOpen(t *testing.T) {
	logs := &bytes.Buffer{}
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	repo := &countingPurchaseRepo{}
	api := redisHTTPTestAPI(t, clk, &countingCatalog{}, repo, failingLimiter{t}, nil, logs)
	rec := postPurchase(t, api, agentAuth, "outage")
	if rec.Code != http.StatusAccepted || repo.creates != 1 {
		t.Fatalf("purchase during outage: %d %s, payment creates = %d", rec.Code, rec.Body, repo.creates)
	}
	for _, h := range []string{"RateLimit-Limit", "RateLimit-Remaining", "RateLimit-Reset", "Retry-After"} {
		if rec.Header().Get(h) != "" {
			t.Errorf("unexpected %s on limiter error", h)
		}
	}
	if !strings.Contains(logs.String(), "msg=ratelimit_fail_open") ||
		!strings.Contains(logs.String(), "request_id="+rec.Header().Get("X-Request-ID")) ||
		strings.Contains(logs.String(), "apk_test_agent") {
		t.Fatalf("unexpected fail-open log: %s", logs)
	}
	rec = call(api, "/metrics", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "agentpay_ratelimit_fail_open_total 1\n") {
		t.Fatalf("/metrics does not report one fail-open: %d", rec.Code)
	}
}

func TestCatalogCacheHit(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	repo := &countingCatalog{}
	payments := &countingPurchaseRepo{}
	api := redisHTTPTestAPI(t, clk, repo, payments, nil, cache.NewMemory(clk), &bytes.Buffer{})
	first := call(api, "/v1/services", agentAuth)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "http://gw.test/paid/market-data") ||
		strings.Contains(first.Body.String(), "upstream_url") {
		t.Fatalf("agent catalog: %d %s", first.Code, first.Body)
	}
	clk.Advance(59 * time.Second)
	second := call(api, "/v1/services", agentAuth)
	if second.Code != http.StatusOK || second.Body.String() != first.Body.String() || repo.lists != 1 {
		t.Fatalf("catalog cache hit: %d %s, repository lists = %d", second.Code, second.Body, repo.lists)
	}
	rec := call(api, "/v1/admin/services", "Bearer admin-secret")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "upstream_url") || repo.lists != 2 {
		t.Fatalf("admin catalog: %d %s, repository lists = %d", rec.Code, rec.Body, repo.lists)
	}
	if rec := postPurchase(t, api, agentAuth, "uncached-purchase"); rec.Code != http.StatusAccepted || repo.gets != 1 {
		t.Fatalf("purchase catalog lookup: %d %s, repository gets = %d", rec.Code, rec.Body, repo.gets)
	}
	clk.Advance(time.Second)
	if rec := call(api, "/v1/services", agentAuth); rec.Code != http.StatusOK || repo.lists != 3 {
		t.Fatalf("catalog after TTL: %d %s, repository lists = %d", rec.Code, rec.Body, repo.lists)
	}
}

func TestCatalogFallsThroughWhenRedisDown(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	repo := &countingCatalog{}
	api := redisHTTPTestAPI(t, clk, repo, nil, nil, failingCatalogCache{}, &bytes.Buffer{})
	if rec := call(api, "/v1/services", ""); rec.Code != http.StatusUnauthorized || repo.lists != 0 {
		t.Fatalf("unauthenticated catalog: %d, repository lists = %d", rec.Code, repo.lists)
	}
	if rec := call(api, "/v1/services", agentAuth); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "http://gw.test/paid/market-data") || repo.lists != 1 {
		t.Fatalf("catalog during outage: %d %s, repository lists = %d", rec.Code, rec.Body, repo.lists)
	}
}

func redisHTTPTestAPI(t *testing.T, clk clock.Clock, catalogRepo catalog.Repository, repo *countingPurchaseRepo, limiter ratelimit.Limiter, catalogCache cache.Cache, logs *bytes.Buffer) http.Handler {
	t.Helper()
	deps := Deps{
		Config: config.Config{
			AdminToken: config.NewSecret([]byte("admin-secret")), GatewayPublicURL: "http://gw.test",
			RateLimitRate: 2, RateLimitBurst: 1,
		},
		Log: slog.New(slog.NewTextHandler(logs, nil)), Clock: clk,
		Catalog: catalogRepo, CatalogCache: catalogCache, PurchaseLimiter: limiter,
	}
	if repo != nil {
		deps.Purchases = purchase.NewService(repo, catalogRepo, purchase.FakeProcessor{}, clk, rand.Reader)
	}
	return newRedisHTTPTestRouter(t, deps)
}

func newRedisHTTPTestRouter(t *testing.T, deps Deps) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	deps.NewTicker = func(time.Duration) Ticker { return nil }
	deps.After = time.After
	deps.AgentKeys = redisHTTPKeys{}
	a, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	return a.apiServer().handler
}

func postPurchase(t *testing.T, api http.Handler, auth, key string) *httptest.ResponseRecorder {
	t.Helper()
	body := strings.NewReader(`{"service_id":"` + testServiceID + `","request":{}}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/purchases", body)
	req.Header.Set("Authorization", auth)
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	return rec
}

type redisHTTPKeys struct{}

func (redisHTTPKeys) LookupByKeyHash(_ context.Context, hash [32]byte) (httpapi.AgentPrincipal, error) {
	if hash == sha256.Sum256([]byte("apk_test_agent")) || hash == sha256.Sum256([]byte("apk_test_rotated")) {
		return httpapi.AgentPrincipal{AgentID: testAgentID, Status: httpapi.AgentActive}, nil
	}
	return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
}

type countingCatalog struct {
	lists int
	gets  int
}

func (r *countingCatalog) List(ctx context.Context) ([]catalog.Service, error) {
	r.lists++
	return fakeCatalog{}.List(ctx)
}

func (r *countingCatalog) Get(ctx context.Context, id string) (catalog.Service, error) {
	r.gets++
	services, err := (fakeCatalog{}).List(ctx)
	if err != nil {
		return catalog.Service{}, err
	}
	if id != services[0].ID {
		return catalog.Service{}, catalog.ErrNotFound
	}
	return services[0], nil
}

type countingPurchaseRepo struct {
	purchase.Repository
	keyReads int
	creates  int
	payment  purchase.Payment
}

func (r *countingPurchaseRepo) FindByKey(ctx context.Context, _, _ string) (purchase.Payment, *purchase.UpstreamResponse, [32]byte, bool, error) {
	r.keyReads++
	return purchase.Payment{}, nil, [32]byte{}, false, ctx.Err()
}

func (r *countingPurchaseRepo) Create(ctx context.Context, p purchase.Payment, _ string, _ [32]byte, _ json.RawMessage) (purchase.Payment, *purchase.UpstreamResponse, bool, error) {
	r.creates++
	r.payment = p
	return p, nil, false, ctx.Err()
}

func (r *countingPurchaseRepo) MarkUnknown(context.Context, string, string, *string, *string, time.Time) (purchase.Payment, error) {
	r.payment.State = purchase.StateUnknown
	return r.payment, nil
}

func (r *countingPurchaseRepo) Get(context.Context, string, string) (purchase.Payment, *purchase.UpstreamResponse, error) {
	return r.payment, nil, nil
}

type failingLimiter struct{ t *testing.T }

func (f failingLimiter) Allow(ctx context.Context, agent string, now time.Time, limits ratelimit.Limits) (ratelimit.Decision, error) {
	f.t.Helper()
	if _, ok := ctx.Deadline(); !ok {
		f.t.Error("limiter call has no deadline")
	}
	if agent != testAgentID || !now.Equal(time.Unix(1_700_000_000, 0)) || limits != (ratelimit.Limits{Rate: 2, Burst: 1}) {
		f.t.Errorf("unexpected limiter arguments: %q %v %+v", agent, now, limits)
	}
	return ratelimit.Decision{}, errors.New("Redis unavailable")
}

type failingCatalogCache struct{}

func (failingCatalogCache) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, errors.New("Redis unavailable")
}

func (failingCatalogCache) Set(context.Context, string, []byte, time.Duration) error {
	return errors.New("Redis unavailable")
}
