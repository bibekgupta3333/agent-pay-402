package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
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

	// Server names this listener ("api", "gateway") in metric labels.
	Server string
	// Metrics, if set, records every request and serves GET /metrics (D-34).
	Metrics *Metrics
	// Auth, if set, adds the /v1 (agent key) and /v1/admin (admin token) groups (D-20).
	// The gateway has none: x402 payment is its only authentication (D-03).
	Auth *Authenticator
}

// Router is the Gin engine plus the authenticated route groups handlers mount on.
// Agent and Admin are nil when Deps.Auth is nil.
type Router struct {
	Engine *gin.Engine
	Agent  *gin.RouterGroup // /v1, agent key required
	Admin  *gin.RouterGroup // /v1/admin, admin token required
}

// ServeHTTP makes Router an http.Handler.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) { r.Engine.ServeHTTP(w, req) }

// NewRouter builds the Gin engine shared by the api and gateway modes: request IDs,
// metrics, slog request logging, slog recovery, problem+json errors (D-29, D-33, D-34),
// the unauthenticated /livez, /readyz and /metrics, and the authenticated groups.
// Missing dependencies are a wiring bug, so NewRouter panics on them.
func NewRouter(deps Deps) *Router {
	if deps.Log == nil || deps.Clock == nil || deps.Ready == nil {
		panic("httpapi.NewRouter: Log, Clock and Ready are required")
	}
	h := &HealthHandler{ready: deps.Ready, check: deps.Check, log: deps.Log}

	r := gin.New()
	r.HandleMethodNotAllowed = true
	// Order matters: the ID exists before anything logs; metrics and the logger wrap
	// Recovery so a recovered panic still counts and logs as a 500; Problems sits
	// innermost so every Abort(c, err) is problem+json before the outer layers read the status.
	mw := []gin.HandlerFunc{RequestID()}
	if deps.Metrics != nil {
		mw = append(mw, deps.Metrics.Middleware(deps.Server, deps.Clock))
	}
	mw = append(mw, RequestLogger(deps.Log, deps.Clock), Recovery(deps.Log), Problems(deps.Log))
	r.Use(mw...)
	if deps.Auth != nil {
		r.Use(LocalAdminCORS())
	}
	r.NoRoute(func(c *gin.Context) { Abort(c, NewError(CodeNotFound, "no such route")) })
	r.NoMethod(func(c *gin.Context) {
		// RFC 9110 §15.5.6: a 405 lists the methods the path does accept. Routes are read
		// per request because handlers mount after NewRouter returns.
		if allow := AllowedMethods(r.Routes(), c.Request.URL.Path); allow != "" {
			c.Header("Allow", allow)
		}
		Abort(c, NewError(CodeMethodNotAllowed, "method not allowed on this route"))
	})

	// Unauthenticated: probes and Prometheus (api-design.md §5).
	r.GET("/livez", h.Livez)
	r.GET("/readyz", h.Readyz)
	if deps.Metrics != nil {
		r.GET("/metrics", deps.Metrics.Handler())
	}

	rt := &Router{Engine: r}
	if deps.Auth != nil {
		// Siblings, not nested: /v1/admin must not also run agent auth.
		rt.Agent = r.Group("/v1", deps.Auth.AgentAuth())
		rt.Admin = r.Group("/v1/admin", deps.Auth.AdminAuth())
	}
	return rt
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

// AllowedMethods returns the sorted, comma-separated methods whose route template
// matches path, for the Allow header. Pure.
func AllowedMethods(routes gin.RoutesInfo, path string) string {
	var methods []string
	for _, rt := range routes {
		if routeMatches(rt.Path, path) && !slices.Contains(methods, rt.Method) {
			methods = append(methods, rt.Method)
		}
	}
	slices.Sort(methods)
	return strings.Join(methods, ", ")
}

// routeMatches reports whether a Gin route template (":param" one segment, "*rest" the
// remainder) matches a request path. Pure.
func routeMatches(template, path string) bool {
	ts := strings.Split(strings.Trim(template, "/"), "/")
	ps := strings.Split(strings.Trim(path, "/"), "/")
	for i, seg := range ts {
		if strings.HasPrefix(seg, "*") {
			return true
		}
		if i >= len(ps) {
			return false
		}
		if strings.HasPrefix(seg, ":") {
			if ps[i] == "" {
				return false
			}
			continue
		}
		if seg != ps[i] {
			return false
		}
	}
	return len(ts) == len(ps)
}
