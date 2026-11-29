package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

func wiredApp(t *testing.T) *App {
	t.Helper()
	gin.SetMode(gin.TestMode)
	a, err := New(Deps{
		Config:    config.Config{AdminToken: config.NewSecret([]byte("admin-secret"))},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock:     clock.NewFake(time.Unix(1_700_000_000, 0)),
		NewTicker: func(time.Duration) Ticker { return nil },
		After:     time.After,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func call(h http.Handler, path, authz string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestAPIWiresAuthGroups: the api router has both groups, the stub lookup rejects every
// agent key, and the configured admin token opens /v1/admin.
func TestAPIWiresAuthGroups(t *testing.T) {
	rt, ok := wiredApp(t).apiServer().handler.(*httpapi.Router)
	if !ok || rt.Agent == nil || rt.Admin == nil {
		t.Fatalf("api router lacks auth groups: %#v", rt)
	}
	rt.Agent.GET("/budget", func(c *gin.Context) { c.Status(http.StatusOK) })
	rt.Admin.GET("/agents", func(c *gin.Context) { c.Status(http.StatusOK) })

	if rec := call(rt, "/v1/budget", "Bearer apk_test_anything"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stub lookup must reject every key, got %d", rec.Code)
	}
	if rec := call(rt, "/v1/admin/agents", "Bearer admin-secret"); rec.Code != http.StatusOK {
		t.Fatalf("admin token: got %d", rec.Code)
	}
	if rec := call(rt, "/v1/admin/agents", "Bearer wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong admin token: got %d", rec.Code)
	}
}

func TestGatewayHasNoAuthGroups(t *testing.T) {
	rt, ok := wiredApp(t).gatewayServer().handler.(*httpapi.Router)
	if !ok || rt.Agent != nil || rt.Admin != nil {
		t.Fatalf("gateway router must not have /v1 groups: %#v", rt)
	}
}

// fakeCatalog serves one fixed service.
type fakeCatalog struct{}

func (fakeCatalog) List(context.Context) ([]catalog.Service, error) {
	return []catalog.Service{{
		ID: "0193a0b1-1111-7000-8000-000000000001", Name: "Market data API",
		GatewayPath: "/paid/market-data", Price: 50000,
	}}, nil
}

func (fakeCatalog) Get(context.Context, string) (catalog.Service, error) {
	return catalog.Service{}, catalog.ErrNotFound
}

// TestAPIServesCatalog: the api server mounts the catalog (agent auth on /v1/services, the
// admin view on /v1/admin/services) with gateway_url under GatewayPublicURL; the gateway does not.
func TestAPIServesCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a, err := New(Deps{
		Config: config.Config{
			AdminToken:       config.NewSecret([]byte("admin-secret")),
			GatewayPublicURL: "http://gw.test",
		},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock:     clock.NewFake(time.Unix(1_700_000_000, 0)),
		NewTicker: func(time.Duration) Ticker { return nil },
		After:     time.After,
		Catalog:   fakeCatalog{},
	})
	if err != nil {
		t.Fatal(err)
	}
	api := a.apiServer().handler
	if rec := call(api, "/v1/services", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("/v1/services without a key: %d", rec.Code)
	}
	rec := call(api, "/v1/admin/services", "Bearer admin-secret")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"gateway_url":"http://gw.test/paid/market-data"`) {
		t.Fatalf("/v1/admin/services: %d %s", rec.Code, rec.Body)
	}
	if rec := call(a.gatewayServer().handler, "/v1/services", "Bearer admin-secret"); rec.Code != http.StatusNotFound {
		t.Fatalf("gateway must not serve the catalog: %d", rec.Code)
	}
}

// TestMetricsSharedAcrossServers: in `all` mode both servers record into one registry,
// told apart by the server label, and both serve /metrics with Go runtime metrics.
func TestMetricsSharedAcrossServers(t *testing.T) {
	a := wiredApp(t)
	api, gw := a.apiServer().handler, a.gatewayServer().handler
	call(api, "/livez", "")
	call(gw, "/livez", "")
	for name, h := range map[string]http.Handler{"api": api, "gateway": gw} {
		rec := call(h, "/metrics", "")
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s /metrics: %d", name, rec.Code)
		}
		for _, want := range []string{`server="api"`, `server="gateway"`, "go_goroutines"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s /metrics lacks %s", name, want)
			}
		}
	}
}
