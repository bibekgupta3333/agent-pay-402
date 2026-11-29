package httpapi_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

// TestCodeCatalogue pins the api-design.md §1.7 table: a changed status is a breaking change.
func TestCodeCatalogue(t *testing.T) {
	want := map[httpapi.Code]int{
		"invalid_request": 400, "idempotency_key_required": 400,
		"unauthenticated": 401, "forbidden": 403, "not_found": 404, "method_not_allowed": 405,
		"idempotency_conflict": 409, "request_in_progress": 409, "invalid_state": 409,
		"version_conflict": 409, "demo_in_progress": 409, "payload_too_large": 413,
		"rate_limited": 429, "insufficient_budget": 422, "policy_denied": 422,
		"price_exceeds_max": 422, "internal": 500, "upstream_failed": 502,
		"payment_failed": 502, "not_ready": 503,
	}
	codes := httpapi.Codes()
	if len(codes) != len(want) {
		t.Fatalf("catalogue has %d codes, want %d", len(codes), len(want))
	}
	seen := map[httpapi.Code]bool{}
	for _, c := range codes {
		if seen[c] {
			t.Errorf("duplicate code %q", c)
		}
		seen[c] = true
		status, title, ok := c.Spec()
		if !ok || title == "" {
			t.Errorf("%q: no spec", c)
		}
		if status != want[c] {
			t.Errorf("%q: status %d, want %d", c, status, want[c])
		}
		if status == http.StatusPaymentRequired {
			t.Errorf("%q: 402 is reserved for x402", c)
		}
	}
	if _, _, ok := httpapi.Code("nope").Spec(); ok {
		t.Error("unknown code has a spec")
	}
}

// problemRouter returns a router with one route that aborts with err, and the log buffer.
func problemRouter(t *testing.T, err error) (*httpapi.Router, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	r := newRouter(t, httpapi.NewReadiness(), &logs)
	r.Engine.POST("/v1/thing", func(c *gin.Context) { httpapi.Abort(c, err) })
	return r, &logs
}

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != httpapi.ProblemContentType {
		t.Fatalf("content type %q, want %q", ct, httpapi.ProblemContentType)
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode problem %q: %v", rec.Body.String(), err)
	}
	return m
}

func TestProblemJSONShape(t *testing.T) {
	r, _ := problemRouter(t, &httpapi.Error{
		Code:      httpapi.CodeInsufficientBudget,
		Detail:    "Requested 800000, available 312000.",
		PaymentID: "0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/thing?x=1", nil)
	req.Header.Set(httpapi.RequestIDHeader, "req-1")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422", rec.Code)
	}
	got := decodeProblem(t, rec)
	want := map[string]any{
		"type":       "https://agentpay.dev/problems/insufficient_budget",
		"title":      "Insufficient budget",
		"status":     float64(422),
		"code":       "insufficient_budget",
		"detail":     "Requested 800000, available 312000.",
		"instance":   "/v1/thing",
		"request_id": "req-1",
		"payment_id": "0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01",
	}
	if len(got) != len(want) {
		t.Errorf("keys = %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
}

func TestProblemExtensions(t *testing.T) {
	r, _ := problemRouter(t, &httpapi.Error{
		Code:   httpapi.CodeInvalidRequest,
		Detail: "validation failed",
		Errors: []httpapi.FieldError{{Field: "amount", Message: "must be positive"}},
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/thing", nil))
	var p httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 400 || len(p.Errors) != 1 || p.Errors[0].Field != "amount" {
		t.Fatalf("got %d %+v", rec.Code, p)
	}
}

// TestInternalErrorsDoNotLeak proves a 500 never carries internal text, whether the
// handler returned a plain error, httpapi.Internal, a CodeInternal with a detail, or a
// code outside the catalogue; the cause still reaches the log.
func TestInternalErrorsDoNotLeak(t *testing.T) {
	const secret = "pq: password authentication failed for user agentpay"
	cases := map[string]error{
		"plain":          fmt.Errorf("load agent: %w", errors.New(secret)),
		"internal":       httpapi.Internal(errors.New(secret)),
		"internalDetail": &httpapi.Error{Code: httpapi.CodeInternal, Detail: secret},
		"unknownCode":    &httpapi.Error{Code: "made_up", Detail: secret, PaymentID: "p", Err: errors.New(secret)},
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			r, logs := problemRouter(t, err)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/thing", nil))
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status %d, want 500", rec.Code)
			}
			p := decodeProblem(t, rec)
			if p["code"] != "internal" || p["detail"] != "internal server error" || p["payment_id"] != nil {
				t.Fatalf("problem = %v", p)
			}
			if strings.Contains(rec.Body.String(), "password") {
				t.Fatalf("body leaks internal text: %s", rec.Body)
			}
			if !strings.Contains(logs.String(), "password authentication failed") {
				t.Fatalf("cause missing from log: %s", logs)
			}
		})
	}
}

func TestClientErrorsAreNotLoggedAsFailures(t *testing.T) {
	r, logs := problemRouter(t, httpapi.NewError(httpapi.CodeNotFound, "no such payment"))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/thing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(logs.String(), "request failed") {
		t.Fatalf("4xx logged as failure: %s", logs)
	}
}

func TestNoRouteAndNoMethodAreProblems(t *testing.T) {
	r := newRouter(t, httpapi.NewReadiness(), io.Discard)

	rec := get(r, "/nope", nil)
	if p := decodeProblem(t, rec); rec.Code != 404 || p["code"] != "not_found" || p["instance"] != "/nope" {
		t.Fatalf("no route: %d %v", rec.Code, p)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/livez", nil))
	if p := decodeProblem(t, rec); rec.Code != 405 || p["code"] != "method_not_allowed" {
		t.Fatalf("no method: %d %v", rec.Code, p)
	}
	if got := rec.Header().Get("Allow"); got != "GET" {
		t.Fatalf("Allow = %q, want GET", got)
	}
	r.Engine.POST("/items/:id", func(*gin.Context) {})
	r.Engine.PUT("/items/:id", func(*gin.Context) {})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/items/42", nil))
	if got := rec.Header().Get("Allow"); rec.Code != 405 || got != "POST, PUT" {
		t.Fatalf("templated route: %d Allow = %q, want POST, PUT", rec.Code, got)
	}
}

func TestAllowedMethods(t *testing.T) {
	routes := gin.RoutesInfo{
		{Method: "GET", Path: "/v1/purchases"},
		{Method: "POST", Path: "/v1/purchases"},
		{Method: "GET", Path: "/v1/purchases/:id"},
		{Method: "GET", Path: "/files/*rest"},
	}
	for path, want := range map[string]string{
		"/v1/purchases":        "GET, POST",
		"/v1/purchases/abc":    "GET",
		"/v1/purchases/a/b":    "",
		"/v1":                  "",
		"/files/a/b/c":         "GET",
		"/v1/purchases/":       "GET, POST",
		"/nothing/here/at/all": "",
	} {
		if got := httpapi.AllowedMethods(routes, path); got != want {
			t.Errorf("AllowedMethods(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestErrorWrapsCause(t *testing.T) {
	cause := errors.New("boom")
	e := httpapi.Internal(cause)
	if !errors.Is(e, cause) {
		t.Fatal("errors.Is through *Error failed")
	}
	if got := httpapi.NewError(httpapi.CodeForbidden, "x").Error(); got != "forbidden: x" {
		t.Fatalf("Error() = %q", got)
	}
}
