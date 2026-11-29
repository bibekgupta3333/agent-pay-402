package merchant

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

// StatusClientClosedRequest (nginx's 499) is logged when the caller leaves during a delay.
const StatusClientClosedRequest = 499

// MaxDelay bounds ?delay_ms= so a test knob cannot pin a connection for long.
const MaxDelay = 30 * time.Second

// Paths of the five upstream APIs; the seeded catalog points at them (D-24).
const (
	PathMarketData    = "/market-data"
	PathFundamentals  = "/fundamentals"
	PathNews          = "/news"
	PathSentiment     = "/sentiment"
	PathPremiumReport = "/premium-report"
)

// ErrBadDelay is returned by ParseDelay for a value that is not 0..MaxDelay in ms.
var ErrBadDelay = fmt.Errorf("delay_ms must be an integer from 0 to %d", MaxDelay.Milliseconds())

// ParseDelay reads ?delay_ms=: empty means no delay. Pure.
func ParseDelay(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms < 0 || ms > MaxDelay.Milliseconds() {
		return 0, ErrBadDelay
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// Deps are the router's dependencies. All are required.
type Deps struct {
	Log   *slog.Logger
	Clock httpapi.Clock // request-log latency (D-32)
	Ready httpapi.ReadyChecker
	// After waits for ?delay_ms=; main passes time.After, tests a channel they control.
	After func(time.Duration) <-chan time.Time
}

// NewRouter builds the merchant's Gin engine. The merchant stands in for a third-party
// API, so it reuses only httpapi's request-ID, slog logging and recovery middleware
// (D-29, D-34), not AgentPay's problem+json catalogue: its errors are plain
// {"error": "<code>", "message": "..."} bodies. It panics on missing deps (wiring bug).
func NewRouter(deps Deps) *gin.Engine {
	if deps.Log == nil || deps.Clock == nil || deps.Ready == nil || deps.After == nil {
		panic("merchant.NewRouter: Log, Clock, Ready and After are required")
	}
	r := gin.New()
	r.Use(httpapi.RequestID(), httpapi.RequestLogger(deps.Log, deps.Clock), httpapi.Recovery(deps.Log))
	r.NoRoute(func(c *gin.Context) { writeError(c, http.StatusNotFound, "not_found", "no such route") })

	h := &Handler{after: deps.After, ready: deps.Ready}
	r.GET("/livez", h.livez)
	r.GET("/readyz", h.readyz)
	r.GET(PathMarketData, h.serve(func(t string) any { return NewMarketData(t) }))
	r.GET(PathFundamentals, h.serve(func(t string) any { return NewFundamentals(t) }))
	r.GET(PathNews, h.serve(func(t string) any { return NewNews(t) }))
	r.GET(PathSentiment, h.serve(func(t string) any { return NewSentiment(t) }))
	r.GET(PathPremiumReport, h.serve(func(t string) any { return NewPremiumReport(t) }))
	return r
}

// Handler serves the canned APIs and applies the test knobs.
type Handler struct {
	after func(time.Duration) <-chan time.Time
	ready httpapi.ReadyChecker
}

// ErrorBody is the merchant's own error shape, deliberately unlike AgentPay's problem+json.
type ErrorBody struct {
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

// writeError aborts the request with a plain JSON error.
func writeError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, ErrorBody{Error: code, Message: message})
}

func (h *Handler) livez(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) }

// readyz is 503 once shutdown starts, so compose and Kubernetes stop routing to us.
func (h *Handler) readyz(c *gin.Context) {
	if !h.ready.Ready() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "draining"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// serve wraps a pure payload builder with ticker parsing and the delay/fail knobs.
// Order: validate everything first, then wait, then fail or answer, so a slow failure
// (delay_ms + fail=1) is possible.
func (h *Handler) serve(build func(ticker string) any) gin.HandlerFunc {
	return func(c *gin.Context) {
		ticker, err := ParseTicker(c.Query("ticker"))
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_ticker", err.Error())
			return
		}
		delay, err := ParseDelay(c.Query("delay_ms"))
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_delay", err.Error())
			return
		}
		if delay > 0 {
			select {
			case <-h.after(delay):
			case <-c.Request.Context().Done():
				// The caller gave up (e.g. the gateway timed out); nobody reads a reply, but
				// the request log should say so instead of Gin's default 200.
				c.AbortWithStatus(StatusClientClosedRequest)
				return
			}
		}
		if c.Query("fail") == "1" {
			writeError(c, http.StatusInternalServerError, "upstream_failure", "failure requested with fail=1")
			return
		}
		c.JSON(http.StatusOK, build(ticker))
	}
}
