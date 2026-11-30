package httpapi_test

import (
	"bytes"
	"context"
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

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

type fixedClock struct{}

func (fixedClock) Now() time.Time { return time.Unix(0, 0) }

func newRouter(t *testing.T, ready *httpapi.Readiness, out io.Writer) *httpapi.Router {
	t.Helper()
	return routerWith(t, httpapi.Deps{Ready: ready}, out)
}

// routerWith fills in Log (writing JSON to out) and Clock, and builds the router.
func routerWith(t *testing.T, deps httpapi.Deps, out io.Writer) *httpapi.Router {
	t.Helper()
	gin.SetMode(gin.TestMode)
	deps.Log = slog.New(slog.NewJSONHandler(out, nil))
	deps.Clock = fixedClock{}
	return httpapi.NewRouter(deps)
}

func get(r http.Handler, path string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func status(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Status string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return body.Status
}

func TestLivez(t *testing.T) {
	r := newRouter(t, httpapi.NewReadiness(), io.Discard) // liveness ignores readiness
	rec := get(r, "/livez", nil)
	if rec.Code != http.StatusOK || status(t, rec) != "ok" {
		t.Fatalf("got %d %s, want 200 ok", rec.Code, rec.Body)
	}
}

func TestReadyz(t *testing.T) {
	ready := httpapi.NewReadiness()
	r := newRouter(t, ready, io.Discard)

	if rec := get(r, "/readyz", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("before ready: got %d, want 503", rec.Code)
	}
	ready.Set(true)
	if rec := get(r, "/readyz", nil); rec.Code != http.StatusOK || status(t, rec) != "ok" {
		t.Fatalf("ready: got %d %s, want 200 ok", rec.Code, rec.Body)
	}
	ready.Set(false) // D-49: shutdown flips readiness first
	if rec := get(r, "/readyz", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining: got %d, want 503", rec.Code)
	}
}

func TestReadyzAcceptsNewerSchema(t *testing.T) {
	ready := httpapi.NewReadiness()
	ready.Set(true)
	r := routerWith(t, httpapi.Deps{
		Ready: ready,
		Check: app.SchemaCheck(func(context.Context) (int, error) { return 2, nil }, 1),
	}, io.Discard)

	if rec := get(r, "/readyz", nil); rec.Code != http.StatusOK || status(t, rec) != "ok" {
		t.Fatalf("newer schema: got %d %s, want 200 ok", rec.Code, rec.Body)
	}
}

func TestReadyzRunsCheck(t *testing.T) {
	ready := httpapi.NewReadiness()
	ready.Set(true)
	var checkErr error
	calls := 0
	gin.SetMode(gin.TestMode)
	r := httpapi.NewRouter(httpapi.Deps{
		Log:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Clock: fixedClock{},
		Ready: ready,
		Check: func(ctx context.Context) error {
			calls++
			if _, ok := ctx.Deadline(); !ok {
				t.Error("check ctx has no deadline")
			}
			return checkErr
		},
	})

	if rec := get(r, "/readyz", nil); rec.Code != http.StatusOK {
		t.Fatalf("check ok: got %d, want 200", rec.Code)
	}
	checkErr = errors.New("schema version 0 < 1")
	rec := get(r, "/readyz", nil)
	if rec.Code != http.StatusServiceUnavailable || status(t, rec) != "not_ready" {
		t.Fatalf("check failing: got %d %s, want 503 not_ready", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "schema") {
		t.Fatalf("probe body leaks the check error: %s", rec.Body)
	}
	if rec := get(r, "/livez", nil); rec.Code != http.StatusOK {
		t.Fatalf("livez must ignore the check: got %d", rec.Code)
	}
	ready.Set(false)
	before := calls
	if rec := get(r, "/readyz", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining: got %d, want 503", rec.Code)
	}
	if calls != before {
		t.Fatal("check ran while draining")
	}
}

func TestRequestIDEcho(t *testing.T) {
	var logs bytes.Buffer
	r := newRouter(t, httpapi.NewReadiness(), &logs)

	rec := get(r, "/livez", map[string]string{httpapi.RequestIDHeader: "abc-123"})
	if got := rec.Header().Get(httpapi.RequestIDHeader); got != "abc-123" {
		t.Fatalf("echo: got %q, want abc-123", got)
	}
	if !strings.Contains(logs.String(), `"request_id":"abc-123"`) {
		t.Fatalf("request log missing request_id: %s", logs.String())
	}

	rec = get(r, "/livez", nil)
	if got := rec.Header().Get(httpapi.RequestIDHeader); len(got) != 32 {
		t.Fatalf("generated: got %q, want 32 hex chars", got)
	}

	rec = get(r, "/livez", map[string]string{httpapi.RequestIDHeader: "bad id"})
	if got := rec.Header().Get(httpapi.RequestIDHeader); got == "bad id" || got == "" {
		t.Fatalf("invalid id must be replaced, got %q", got)
	}
}

func TestRecoveryReturnsProblemAndLogs(t *testing.T) {
	var logs bytes.Buffer
	r := newRouter(t, httpapi.NewReadiness(), &logs)
	r.Engine.GET("/panic", func(*gin.Context) { panic("kaboom") })

	rec := get(r, "/panic", map[string]string{httpapi.RequestIDHeader: "req-panic"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != httpapi.ProblemContentType {
		t.Fatalf("content type %q, want %q", ct, httpapi.ProblemContentType)
	}
	var p httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("decode problem %q: %v", rec.Body.String(), err)
	}
	if p.Status != 500 || p.Code != httpapi.CodeInternal || p.RequestID != "req-panic" {
		t.Fatalf("problem = %+v", p)
	}
	if got := rec.Header().Get(httpapi.RequestIDHeader); got != "req-panic" {
		t.Fatalf("X-Request-ID on 500: %q", got)
	}

	var panicLine, requestLine bool
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		switch entry["msg"] {
		case "http panic":
			panicLine = entry["panic"] == "kaboom" && entry["request_id"] == "req-panic"
		case "http request":
			requestLine = entry["status"] == float64(500) && entry["request_id"] == "req-panic"
		}
	}
	if !panicLine || !requestLine {
		t.Fatalf("want panic and 500 request log lines with request_id, got:\n%s", logs.String())
	}
}

func TestValidRequestID(t *testing.T) {
	long := strings.Repeat("a", 129)
	tests := []struct {
		id   string
		want bool
	}{
		{"abc-123", true},
		{long[:128], true},
		{"", false},
		{"has space", false},
		{"tab\t", false},
		{"é", false},
		{long, false},
	}
	for _, tt := range tests {
		if got := httpapi.ValidRequestID(tt.id); got != tt.want {
			t.Errorf("ValidRequestID(%q) = %v, want %v", tt.id, got, tt.want)
		}
	}
}

func TestNewRouterPanicsOnMissingDeps(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("want panic for empty Deps")
		}
	}()
	httpapi.NewRouter(httpapi.Deps{})
}
