package httpapi

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// unmatchedRoute labels requests that matched no route, so scans of random paths add
// one series, not one per path.
const unmatchedRoute = "unmatched"

// Metrics holds the HTTP collectors and serves /metrics from an injected registry
// (D-34). The registry is never prometheus.DefaultRegisterer: tests build their own, and
// in `all` mode the api and gateway servers share one, told apart by the server label.
type Metrics struct {
	requests        *prometheus.CounterVec
	duration        *prometheus.HistogramVec
	handler         http.Handler
	limiterFailOpen prometheus.Counter
}

// NewMetrics registers the HTTP collectors on reg and serves reg's metrics; errors while
// gathering go to log. It returns an error if the collectors are already registered
// (create one Metrics per registry).
func NewMetrics(reg *prometheus.Registry, log *slog.Logger) (*Metrics, error) {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agentpay_http_requests_total",
			Help: "HTTP requests by server, route template, method and status.",
		}, []string{"server", "route", "method", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "agentpay_http_request_duration_seconds",
			Help:    "HTTP request latency by server, route template and method.",
			Buckets: prometheus.DefBuckets,
		}, []string{"server", "route", "method"}),
		limiterFailOpen: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "agentpay_ratelimit_fail_open_total",
			Help: "Purchase requests admitted after a rate limiter error.",
		}),
		handler: promhttp.HandlerFor(reg, promhttp.HandlerOpts{
			Registry: reg,
			ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError), // D-34: slog only
		}),
	}
	for _, c := range []prometheus.Collector{m.requests, m.duration, m.limiterFailOpen} {
		if err := reg.Register(c); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Middleware records one count and one latency sample per request. The route label is
// Gin's template (c.FullPath(), e.g. /v1/purchases/:id), never the raw path, and odd
// methods collapse to OTHER, so label cardinality stays bounded.
func (m *Metrics) Middleware(server string, clk Clock) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := clk.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = unmatchedRoute
		}
		method := MetricMethod(c.Request.Method)
		m.requests.WithLabelValues(server, route, method, strconv.Itoa(c.Writer.Status())).Inc()
		m.duration.WithLabelValues(server, route, method).Observe(clk.Now().Sub(start).Seconds())
	}
}

// RecordRateLimitFailOpen increments the fail-open count without per-agent labels.
func (m *Metrics) RecordRateLimitFailOpen() { m.limiterFailOpen.Inc() }

// Handler serves the Prometheus text format for GET /metrics.
func (m *Metrics) Handler() gin.HandlerFunc { return gin.WrapH(m.handler) }

// MetricMethod maps an HTTP method to a bounded label value. Pure.
func MetricMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "OTHER"
	}
}
