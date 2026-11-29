package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Clock is the time source the request logger needs (D-32). internal/clock satisfies it.
type Clock interface {
	Now() time.Time
}

// ReadyChecker reports whether the process should receive new traffic.
type ReadyChecker interface {
	Ready() bool
}

// Deps are the dependencies of a router. All fields are required.
type Deps struct {
	Log   *slog.Logger
	Clock Clock
	Ready ReadyChecker
}

// NewRouter builds the Gin engine shared by the api and gateway modes: request IDs,
// slog request logging, slog recovery (D-29, D-33, D-34) and the health endpoints.
// Missing dependencies are a wiring bug, so NewRouter panics on them.
func NewRouter(deps Deps) *gin.Engine {
	if deps.Log == nil || deps.Clock == nil || deps.Ready == nil {
		panic("httpapi.NewRouter: Log, Clock and Ready are required")
	}
	h := &HealthHandler{ready: deps.Ready}

	r := gin.New()
	// Order matters: the ID exists before anything logs, and the logger wraps
	// Recovery so a recovered panic is still logged as a 500 request.
	r.Use(RequestID(), RequestLogger(deps.Log, deps.Clock), Recovery(deps.Log))
	r.GET("/livez", h.Livez)
	r.GET("/readyz", h.Readyz)
	return r
}

// HealthHandler serves the liveness and readiness probes.
type HealthHandler struct {
	ready ReadyChecker
}

// Livez reports that the process is alive. It never checks dependencies, so a
// Postgres outage does not make Kubernetes restart every pod.
func (h *HealthHandler) Livez(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Readyz reports whether the process accepts new traffic. It turns 503 when
// shutdown starts (D-49); later it also checks the schema version (D-44).
func (h *HealthHandler) Readyz(c *gin.Context) {
	if !h.ready.Ready() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
