package cache

import (
	"context"
	"errors"
	"time"
)

const (
	// CatalogKey identifies the serialized service list.
	CatalogKey = "catalog:services:v1"
	// CatalogTTL is the maximum age of a cached catalog response (D-42).
	CatalogTTL = 60 * time.Second
)

// Cache stores serialized values with a TTL. A miss returns a false hit and a
// nil error. A backend failure returns an error so callers can observe it.
type Cache interface {
	Get(ctx context.Context, key string) (value []byte, hit bool, err error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
}

// ErrInvalidTTL indicates an expiry below Redis's minimum resolution.
var ErrInvalidTTL = errors.New("cache TTL must be at least one millisecond")

// ReadThrough returns a cached value or loads it from the authoritative source.
// Cache reads and fills are best effort. Source errors are returned to the caller.
func ReadThrough(ctx context.Context, c Cache, key string, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if value, hit, err := c.Get(ctx, key); err == nil && hit {
		return value, nil
	}

	value, err := load(ctx)
	if err != nil {
		return nil, err
	}
	_ = c.Set(ctx, key, value, ttl)
	return value, nil
}
