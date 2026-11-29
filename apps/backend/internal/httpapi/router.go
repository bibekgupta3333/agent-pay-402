package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// ReadyCheckTimeout bounds the per-request readiness check so a slow database
// fails the probe instead of hanging it.
const ReadyCheckTimeout = 2 * time.Second

// Clock is the time source the request logger needs (D-32). clock.System satisfies it.
type Clock interface {
	Now() time.Time
}

// ReadyChecker reports whether the process is still accepting traffic (false while draining).
type ReadyChecker interface {
	Ready() bool
}

// ReadinessCheck is an extra readiness condition run on each /readyz request, for
// example "schema version >= what this binary needs" (D-44). nil means none.
type ReadinessCheck func(ctx context.Context) error

// Deps are the dependencies of a router. Log, Clock and Ready are required.
type Deps struct {
	Log   *slog.Logger
	Clock Clock
	Ready ReadyChecker
	Check ReadinessCheck // optional
}

// NewRouter builds the Gin engine shared by the api and gateway modes: request IDs,
// slog request logging, slog recovery (D-29, D-33, D-34) and the health endpoints.
// Missing dependencies are a wiring bug, so NewRouter panics on them.
func NewRouter(deps Deps) *gin.Engine {
	if deps.Log == nil || deps.Clock == nil || deps.Ready == nil {
		panic("httpapi.NewRouter: Log, Clock and Ready are required")
	}
	h := &HealthHandler{ready: deps.Ready, check: deps.Check, log: deps.Log}

	r := gin.New()
	r.HandleMethodNotAllowed = true
	// Order matters: the ID exists before anything logs, the logger wraps Recovery so a
	// recovered panic is still logged as a 500 request, and Problems sits innermost so it
	// turns every Abort(c, err) into problem+json before the outer layers see the status.
	r.Use(RequestID(), RequestLogger(deps.Log, deps.Clock), Recovery(deps.Log), Problems(deps.Log))
	r.NoRoute(func(c *gin.Context) { Abort(c, NewError(CodeNotFound, "no such route")) })
	r.NoMethod(func(c *gin.Context) { Abort(c, NewError(CodeMethodNotAllowed, "method not allowed on this route")) })
	r.GET("/livez", h.Livez)
	r.GET("/readyz", h.Readyz)
	return r
}

// HealthHandler serves the liveness and readiness probes.
type HealthHandler struct {
	ready ReadyChecker
	check ReadinessCheck
	log   *slog.Logger
}

// Livez reports that the process is alive. It never checks dependencies, so a
// Postgres outage does not make Kubernetes restart every pod.
func (h *HealthHandler) Livez(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Readyz reports whether the process accepts new traffic: 503 once shutdown starts
// (D-49) or while the readiness check fails, e.g. the schema is behind (D-44).
func (h *HealthHandler) Readyz(c *gin.Context) {
	if !h.ready.Ready() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "draining"})
		return
	}
	if h.check != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), ReadyCheckTimeout)
		defer cancel()
		if err := h.check(ctx); err != nil {
			// The reason goes to the log only; the probe body stays generic.
			h.log.WarnContext(ctx, "not ready", "err", err, "request_id", RequestIDFrom(c))
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
