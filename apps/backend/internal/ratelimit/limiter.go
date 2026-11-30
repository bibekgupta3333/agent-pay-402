package ratelimit

import (
	"context"
	"errors"
	"time"
)

// Limits configures the refill rate in requests per second and the maximum burst.
// Both values must be positive. Use the same limits for an agent across callers.
type Limits struct {
	Rate  uint32
	Burst uint32
}

// Decision describes the bucket after the request. ResetAfter is zero when
// another request can proceed, or the wait for the next token otherwise.
// For a denied request it supplies the delay for Retry-After.
type Decision struct {
	Allowed    bool
	Limit      uint32
	Remaining  int64
	ResetAfter time.Duration
}

// Limiter consumes one token from the named agent's bucket when available.
// The caller provides the current time, resolved to microseconds.
// A backend error leaves the decision unspecified so the caller can fail open.
type Limiter interface {
	Allow(ctx context.Context, agentID string, now time.Time, limits Limits) (Decision, error)
}

// ErrInvalidLimits indicates a zero rate or burst.
var ErrInvalidLimits = errors.New("rate and burst must be positive")

func (l Limits) validate() error {
	if l.Rate == 0 || l.Burst == 0 {
		return ErrInvalidLimits
	}
	return nil
}
