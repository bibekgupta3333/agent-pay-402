package merchant_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/merchant"
)

type fixedClock struct{}

func (fixedClock) Now() time.Time { return time.Unix(0, 0) }

// fakeAfter records requested delays; it fires immediately unless block is set.
type fakeAfter struct {
	waits []time.Duration
	block bool
}

func (f *fakeAfter) After(d time.Duration) <-chan time.Time {
	f.waits = append(f.waits, d)
	ch := make(chan time.Time, 1)
	if !f.block {
		ch <- time.Unix(0, 0)
	}
	return ch
}

func newRouter(t *testing.T, after *fakeAfter) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ready := httpapi.NewReadiness()
	ready.Set(true)
	return merchant.NewRouter(merchant.Deps{
		Log:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Clock: fixedClock{},
		Ready: ready,
		After: after.After,
	})
}

func get(t *testing.T, r http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestEndpointsReturnCannedJSON(t *testing.T) {
	r := newRouter(t, &fakeAfter{})
	paths := []string{
		merchant.PathMarketData, merchant.PathFundamentals, merchant.PathNews,
		merchant.PathSentiment, merchant.PathPremiumReport,
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			rec := get(t, r, p+"?ticker=aapl")
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d body %s", rec.Code, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
				t.Fatalf("content-type %q", ct)
			}
			var body struct{ Ticker string }
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Ticker != "AAPL" {
				t.Fatalf("ticker %q, err %v, body %s", body.Ticker, err, rec.Body)
			}
			again := get(t, r, p+"?ticker=AAPL")
			if again.Body.String() != rec.Body.String() {
				t.Fatalf("not deterministic:\n%s\n%s", rec.Body, again.Body)
			}
		})
	}
}

func TestDefaultTicker(t *testing.T) {
	rec := get(t, newRouter(t, &fakeAfter{}), merchant.PathSentiment)
	var body merchant.Sentiment
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Ticker != merchant.DefaultTicker {
		t.Fatalf("got %+v, %v", body, err)
	}
}

// errorCode checks the merchant's own plain-JSON error shape (not AgentPay problem+json).
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("content-type %q, want plain JSON", ct)
	}
	var body merchant.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return body.Error
}

func TestBadInputIs400(t *testing.T) {
	r := newRouter(t, &fakeAfter{})
	tests := map[string]string{
		"?ticker=AA%20PL":      "invalid_ticker",
		"?ticker=WAYTOOLONGXX": "invalid_ticker",
		"?delay_ms=-1":         "invalid_delay",
		"?delay_ms=abc":        "invalid_delay",
		"?delay_ms=30001":      "invalid_delay",
	}
	for q, code := range tests {
		rec := get(t, r, merchant.PathMarketData+q)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", q, rec.Code)
			continue
		}
		if got := errorCode(t, rec); got != code {
			t.Errorf("%s: error %q, want %q", q, got, code)
		}
	}
}

func TestFailKnobReturns500(t *testing.T) {
	r := newRouter(t, &fakeAfter{})
	rec := get(t, r, merchant.PathNews+"?fail=1")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	if got := errorCode(t, rec); got != "upstream_failure" {
		t.Fatalf("error %q, want upstream_failure", got)
	}
	// Only fail=1 fails; other values are ignored.
	if rec := get(t, r, merchant.PathNews+"?fail=0"); rec.Code != http.StatusOK {
		t.Fatalf("fail=0: status %d", rec.Code)
	}
}

func TestDelayKnobWaitsThenAnswers(t *testing.T) {
	after := &fakeAfter{}
	r := newRouter(t, after)
	rec := get(t, r, merchant.PathMarketData+"?delay_ms=1500&fail=1")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500 after the delay", rec.Code)
	}
	if len(after.waits) != 1 || after.waits[0] != 1500*time.Millisecond {
		t.Fatalf("waits %v, want [1.5s]", after.waits)
	}
	get(t, r, merchant.PathMarketData+"?delay_ms=0")
	get(t, r, merchant.PathMarketData)
	if len(after.waits) != 1 {
		t.Fatalf("zero or missing delay must not wait: %v", after.waits)
	}
	get(t, r, merchant.PathMarketData+"?delay_ms=30000")
	if after.waits[len(after.waits)-1] != merchant.MaxDelay {
		t.Fatalf("max delay not honoured: %v", after.waits)
	}
}

func TestDelayStopsWhenCallerGoesAway(t *testing.T) {
	r := newRouter(t, &fakeAfter{block: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, merchant.PathMarketData+"?delay_ms=1000", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { r.ServeHTTP(rec, req); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler kept waiting after the request context was cancelled")
	}
	if rec.Code != merchant.StatusClientClosedRequest {
		t.Fatalf("status %d, want %d", rec.Code, merchant.StatusClientClosedRequest)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("wrote a body for a gone caller: %s", rec.Body)
	}
}

func TestUnknownPathAndMethod(t *testing.T) {
	r := newRouter(t, &fakeAfter{})
	rec := get(t, r, "/nope")
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
		t.Fatalf("unknown path: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, merchant.PathMarketData, nil))
	if rec.Code == http.StatusOK {
		t.Fatal("POST must not be served")
	}
}

func TestHealth(t *testing.T) {
	ready := httpapi.NewReadiness()
	r := merchant.NewRouter(merchant.Deps{
		Log:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Clock: fixedClock{},
		Ready: ready,
		After: (&fakeAfter{}).After,
	})
	if rec := get(t, r, "/livez"); rec.Code != http.StatusOK {
		t.Fatalf("livez %d", rec.Code)
	}
	if rec := get(t, r, "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz before listening: %d, want 503", rec.Code)
	}
	ready.Set(true)
	if rec := get(t, r, "/readyz"); rec.Code != http.StatusOK {
		t.Fatalf("readyz when ready: %d", rec.Code)
	}
}
