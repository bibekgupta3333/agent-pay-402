package ratelimit

import (
	"context"
	"sync"
	"time"
)

const unitsPerToken = int64(time.Second / time.Microsecond)

type bucket struct {
	units int64
	at    int64
}

// Memory is a concurrency-safe in-memory Limiter for tests. Its zero value is ready to use.
type Memory struct {
	mu      sync.Mutex
	buckets map[string]bucket
}

var _ Limiter = (*Memory)(nil)

// Allow consumes a token using the same fixed-point arithmetic as the Redis script.
func (m *Memory) Allow(ctx context.Context, agentID string, now time.Time, limits Limits) (Decision, error) {
	if err := limits.validate(); err != nil {
		return Decision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}

	at := now.UnixMicro()
	capacity := int64(limits.Burst) * unitsPerToken
	rate := int64(limits.Rate)
	state, ok := m.buckets[agentID]
	if !ok {
		state = bucket{units: capacity, at: at}
	}
	elapsed := max(0, at-state.at)
	fillMicros := (capacity + rate - 1) / rate
	state.units = min(capacity, state.units+min(elapsed, fillMicros)*rate)
	state.at = max(state.at, at)

	allowed := state.units >= unitsPerToken
	if allowed {
		state.units -= unitsPerToken
	}
	var resetAfter time.Duration
	if state.units < unitsPerToken {
		wait := (unitsPerToken - state.units + rate - 1) / rate
		resetAfter = time.Duration(state.at-at+wait) * time.Microsecond
	}
	if m.buckets == nil {
		m.buckets = make(map[string]bucket)
	}
	m.buckets[agentID] = state
	return Decision{
		Allowed:    allowed,
		Limit:      limits.Burst,
		Remaining:  state.units / unitsPerToken,
		ResetAfter: resetAfter,
	}, nil
}
