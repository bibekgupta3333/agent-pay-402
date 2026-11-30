package cache

import (
	"bytes"
	"context"
	"sync"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
)

type entry struct {
	value   []byte
	expires time.Time
}

// Memory is a concurrency-safe in-memory Cache for tests.
type Memory struct {
	clock   clock.Clock
	mu      sync.Mutex
	entries map[string]entry
}

var _ Cache = (*Memory)(nil)

// NewMemory creates a cache whose expiry is driven by the supplied clock.
func NewMemory(clock clock.Clock) *Memory {
	return &Memory{clock: clock, entries: make(map[string]entry)}
}

// Get retrieves a copy of the cached value if it is still fresh.
func (m *Memory) Get(ctx context.Context, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	cached, hit := m.entries[key]
	if hit && m.clock.Now().Before(cached.expires) {
		return bytes.Clone(cached.value), true, nil
	}
	delete(m.entries, key)
	return nil, false, nil
}

// Set stores a copy of the value with its TTL.
func (m *Memory) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if ttl < time.Millisecond {
		return ErrInvalidTTL
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	m.entries[key] = entry{value: bytes.Clone(value), expires: m.clock.Now().Add(ttl.Truncate(time.Millisecond))}
	return nil
}
