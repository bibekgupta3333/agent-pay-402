package httpapi

import "sync/atomic"

// Readiness is the flag behind GET /readyz. A server marks itself ready once it is
// listening and not ready as the first step of shutdown (D-49), so Kubernetes stops
// routing new traffic before in-flight requests are drained.
type Readiness struct {
	ready atomic.Bool
}

// NewReadiness returns a flag that starts not ready.
func NewReadiness() *Readiness { return &Readiness{} }

// Set marks the server ready (true) or draining (false).
func (r *Readiness) Set(ready bool) { r.ready.Store(ready) }

// Ready reports whether the server accepts new traffic.
func (r *Readiness) Ready() bool { return r.ready.Load() }
