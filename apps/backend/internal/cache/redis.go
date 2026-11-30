package cache

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const redisPrefix = "agentpay:cache:"

// RedisCache stores cache values in Redis.
type RedisCache struct {
	client redis.StringCmdable
}

var _ Cache = (*RedisCache)(nil)

// NewRedisCache uses a caller-owned client.
func NewRedisCache(client redis.StringCmdable) *RedisCache {
	return &RedisCache{client: client}
}

// Get retrieves a value by key.
func (r *RedisCache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	value, err := r.client.Get(ctx, redisPrefix+key).Bytes()
	switch {
	case errors.Is(err, redis.Nil):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("read Redis cache: %w", err)
	default:
		return value, true, nil
	}
}

// Set writes a value and its TTL atomically.
func (r *RedisCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if ttl < time.Millisecond {
		return ErrInvalidTTL
	}
	if err := r.client.Set(ctx, redisPrefix+key, value, ttl.Truncate(time.Millisecond)).Err(); err != nil {
		return fmt.Errorf("write Redis cache: %w", err)
	}
	return nil
}
