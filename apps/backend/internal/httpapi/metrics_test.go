package httpapi_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

func metricsRouter(t *testing.T, auth *httpapi.Authenticator) (*httpapi.Router, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	m, err := httpapi.NewMetrics(reg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ready := httpapi.NewReadiness()
	ready.Set(true)
	r := routerWith(t, httpapi.Deps{Ready: ready, Server: "api", Metrics: m, Auth: auth}, io.Discard)
	return r, reg
}

// requestCounts returns agentpay_http_requests_total as "route method status" -> count for server.
func requestCounts(t *testing.T, reg *prometheus.Registry, server string) map[string]float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, mf := range mfs {
		if mf.GetName() != "agentpay_http_requests_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			l := map[string]string{}
			for _, lp := range m.GetLabel() {
				l[lp.GetName()] = lp.GetValue()
			}
			if l["server"] == server {
				out[l["route"]+" "+l["method"]+" "+l["status"]] += m.GetCounter().GetValue()
			}
		}
	}
	return out
}

func TestMetricsRouteLabelIsTemplate(t *testing.T) {
	r, reg := metricsRouter(t, nil)
	r.Engine.GET("/items/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	get(r, "/items/123", nil)
	get(r, "/items/456", nil)
	get(r, "/random/scan/path", nil)
	get(r, "/another/one", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("PROPFIND", "/items/1", nil))

	got := requestCounts(t, reg, "api")
	if got["/items/:id GET 204"] != 2 {
		t.Errorf("template series = %v, all = %v", got["/items/:id GET 204"], got)
	}
	if got["unmatched GET 404"] != 2 {
		t.Errorf("unmatched series = %v, all = %v", got["unmatched GET 404"], got)
	}
	if got["unmatched OTHER 405"] != 1 { // NoMethod has no route template
		t.Errorf("odd method not collapsed to OTHER: %v", got)
	}
	for k := range got {
		if strings.Contains(k, "123") || strings.Contains(k, "scan") || strings.Contains(k, "PROPFIND") {
			t.Errorf("raw path or method in labels: %q", k)
		}
	}
}

func TestMetricsEndpoint(t *testing.T) {
	r, _ := metricsRouter(t, nil)
	get(r, "/livez", nil)
	rec := get(r, "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`agentpay_http_requests_total{method="GET",route="/livez",server="api",status="200"} 1`,
		`agentpay_http_request_duration_seconds_bucket{method="GET",route="/livez",server="api",le="+Inf"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output lacks %q:\n%s", want, body)
		}
	}
}

// TestHealthAndMetricsUnauthenticated: with auth groups present, the probes and
// /metrics still answer without credentials, while /v1 and /v1/admin require them.
func TestHealthAndMetricsUnauthenticated(t *testing.T) {
	auth := httpapi.NewAuthenticator(newFakeKeys(), config.NewSecret([]byte(adminToken)))
	r, reg := metricsRouter(t, auth)
	r.Agent.GET("/budget", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.Admin.GET("/agents", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, p := range []string{"/livez", "/readyz", "/metrics"} {
		if rec := get(r, p, nil); rec.Code != http.StatusOK {
			t.Errorf("%s without credentials: %d", p, rec.Code)
		}
	}
	wantProblem(t, get(r, "/v1/budget", nil), http.StatusUnauthorized, httpapi.CodeUnauthenticated)
	wantProblem(t, get(r, "/v1/admin/agents", nil), http.StatusUnauthorized, httpapi.CodeUnauthenticated)
	if rec := get(r, "/v1/admin/agents", bearer("Bearer "+adminToken)); rec.Code != http.StatusOK {
		t.Errorf("admin route with admin token: %d", rec.Code)
	}
	// Admin routes do not run agent auth: the admin token would be 403 there.
	if rec := get(r, "/v1/budget", bearer("Bearer "+agentKey)); rec.Code != http.StatusOK {
		t.Errorf("agent route with agent key: %d", rec.Code)
	}
	// An auth failure is counted under the route template with its status.
	if got := requestCounts(t, reg, "api"); got["/v1/budget GET 401"] != 1 {
		t.Errorf("401 not counted under the template: %v", got)
	}
}

func TestNoAuthNoGroups(t *testing.T) {
	r, _ := metricsRouter(t, nil)
	if r.Agent != nil || r.Admin != nil {
		t.Fatal("groups without an Authenticator")
	}
}

func TestNewMetricsRejectsDoubleRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	if _, err := httpapi.NewMetrics(reg, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if _, err := httpapi.NewMetrics(reg, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("second NewMetrics on one registry succeeded")
	}
}

func TestMetricMethod(t *testing.T) {
	for in, want := range map[string]string{
		"GET": "GET", "POST": "POST", "DELETE": "DELETE", "PATCH": "PATCH",
		"get": "OTHER", "PROPFIND": "OTHER", "": "OTHER",
	} {
		if got := httpapi.MetricMethod(in); got != want {
			t.Errorf("MetricMethod(%q) = %q, want %q", in, got, want)
		}
	}
}
