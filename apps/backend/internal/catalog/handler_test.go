package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

const (
	agentKey   = "apk_test_good"
	adminToken = "admin-secret"
	gatewayURL = "http://localhost:8081/"
)

// fakeRepo serves a fixed list, or err for every call.
type fakeRepo struct {
	services []Service
	err      error
}

func (f fakeRepo) List(context.Context) ([]Service, error) { return f.services, f.err }

func (f fakeRepo) Get(_ context.Context, id string) (Service, error) {
	if f.err != nil {
		return Service{}, f.err
	}
	for _, s := range f.services {
		if s.ID == id {
			return s, nil
		}
	}
	return Service{}, ErrNotFound
}

// fakeKeys knows exactly one agent key.
type fakeKeys struct{}

func (fakeKeys) LookupByKeyHash(_ context.Context, h [32]byte) (httpapi.AgentPrincipal, error) {
	if h == sha256.Sum256([]byte(agentKey)) {
		return httpapi.AgentPrincipal{AgentID: "a1", Name: "test", Status: httpapi.AgentActive}, nil
	}
	return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
}

func newRouter(t *testing.T, repo Repository) *httpapi.Router {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ready := httpapi.NewReadiness()
	ready.Set(true)
	rt := httpapi.NewRouter(httpapi.Deps{
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock: clock.NewFake(time.Unix(1_700_000_000, 0)),
		Ready: ready,
		Auth:  httpapi.NewAuthenticator(fakeKeys{}, config.NewSecret([]byte(adminToken))),
	})
	NewHandler(repo, gatewayURL).Register(rt.Agent, rt.Admin)
	return rt
}

func get(h http.Handler, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func seedRepo() fakeRepo {
	news := validService()
	news.ID = "0193a0b1-1111-7000-8000-000000000003"
	news.Name = "News API"
	news.GatewayPath = "/paid/news"
	news.UpstreamURL = "http://demo-merchant:9001/news"
	news.Price = 20000
	return fakeRepo{services: []Service{validService(), news}}
}

// TestServicesRequireAgentKey: the agent routes are behind agent auth (D-20).
func TestServicesRequireAgentKey(t *testing.T) {
	rt := newRouter(t, seedRepo())
	for _, path := range []string{"/v1/services", "/v1/services/0193a0b1-1111-7000-8000-000000000001"} {
		if rec := get(rt, path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a key = %d, want 401", path, rec.Code)
		}
		if rec := get(rt, path, "apk_test_unknown"); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s with an unknown key = %d, want 401", path, rec.Code)
		}
		if rec := get(rt, path, agentKey); rec.Code != http.StatusOK {
			t.Errorf("%s with a key = %d, want 200: %s", path, rec.Code, rec.Body)
		}
	}
}

// TestServiceGolden pins the agent JSON shape (api-design.md §2.1): price is a string of
// atomic units (D-08) and upstream_url never appears.
func TestServiceGolden(t *testing.T) {
	rec := get(newRouter(t, seedRepo()), "/v1/services/0193a0b1-1111-7000-8000-000000000001", agentKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	want := `{"id":"0193a0b1-1111-7000-8000-000000000001","name":"Market data API",` +
		`"description":"Daily OHLCV for a ticker","method":"GET",` +
		`"gateway_url":"http://localhost:8081/paid/market-data","price":"50000",` +
		`"network":"eip155:84532","asset":"0x036cbd53842c5426634e7929541ec2318f3dcf7e",` +
		`"pay_to":"0x9a1b3c00000000000000000000000000000077e0",` +
		`"merchant":{"id":"0193a0b0-0000-7000-8000-000000000001","name":"Demo Data Co"}}`
	if got := rec.Body.String(); got != want {
		t.Fatalf("body:\n got %s\nwant %s", got, want)
	}
}

func TestServiceList(t *testing.T) {
	rec := get(newRouter(t, seedRepo()), "/v1/services", agentKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if string(body["next_cursor"]) != "null" {
		t.Errorf("next_cursor = %s, want null", body["next_cursor"])
	}
	var data []map[string]any
	if err := json.Unmarshal(body["data"], &data); err != nil {
		t.Fatal(err)
	}
	if len(data) != 2 || data[1]["price"] != "20000" || data[1]["gateway_url"] != "http://localhost:8081/paid/news" {
		t.Fatalf("data = %v", data)
	}
	if strings.Contains(rec.Body.String(), "upstream") || strings.Contains(rec.Body.String(), "demo-merchant") {
		t.Fatal("agent list leaks the upstream URL")
	}
}

func TestServiceListEmptyIsArray(t *testing.T) {
	rec := get(newRouter(t, fakeRepo{}), "/v1/services", agentKey)
	if got := rec.Body.String(); got != `{"data":[],"next_cursor":null}` {
		t.Fatalf("body = %s", got)
	}
}

func TestServiceNotFound(t *testing.T) {
	rt := newRouter(t, seedRepo())
	for _, id := range []string{"0193a0b1-1111-7000-8000-000000000099", "not-a-uuid"} {
		rec := get(rt, "/v1/services/"+id, agentKey)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"not_found"`) {
			t.Errorf("%s: %d %s", id, rec.Code, rec.Body)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpapi.ProblemContentType) {
			t.Errorf("%s: content type %q", id, ct)
		}
	}
}

func TestServiceRepoErrorIs500(t *testing.T) {
	rt := newRouter(t, fakeRepo{err: errors.New("db down: secret detail")})
	for _, path := range []string{"/v1/services", "/v1/services/0193a0b1-1111-7000-8000-000000000001"} {
		rec := get(rt, path, agentKey)
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "secret detail") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := get(rt, "/v1/admin/services", adminToken); rec.Code != http.StatusInternalServerError {
		t.Errorf("admin: %d", rec.Code)
	}
}

// TestAdminServices: admin-token only, and the admin view adds the upstream URL.
func TestAdminServices(t *testing.T) {
	rt := newRouter(t, seedRepo())
	if rec := get(rt, "/v1/admin/services", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token = %d, want 401", rec.Code)
	}
	if rec := get(rt, "/v1/admin/services", agentKey); rec.Code != http.StatusUnauthorized {
		t.Errorf("agent key on admin = %d, want 401", rec.Code)
	}
	rec := get(rt, "/v1/admin/services", adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d: %s", rec.Code, rec.Body)
	}
	var body ListJSON[AdminServiceJSON]
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 2 || body.Data[0].UpstreamURL != "http://demo-merchant:9001/market-data" ||
		body.Data[0].GatewayPath != "/paid/market-data" || body.Data[0].Price != 50000 {
		t.Fatalf("admin data = %+v", body.Data)
	}
}

// TestNoWriteRoutes: the catalog is read-only (D-24); writes are 405, never 2xx.
func TestNoWriteRoutes(t *testing.T) {
	rt := newRouter(t, seedRepo())
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, path := range []string{"/v1/services", "/v1/services/0193a0b1-1111-7000-8000-000000000001"} {
			req := httptest.NewRequest(m, path, nil)
			req.Header.Set("Authorization", "Bearer "+agentKey)
			rec := httptest.NewRecorder()
			rt.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s = %d, want 405", m, path, rec.Code)
			}
		}
	}
}
