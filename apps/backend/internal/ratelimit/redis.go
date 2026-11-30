package ratelimit

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed token_bucket.lua
var tokenBucketLua string

// RedisLimiter stores a token bucket per agent in Redis.
type RedisLimiter struct {
	client redis.Scripter
}

var _ Limiter = (*RedisLimiter)(nil)

// NewRedisLimiter uses a caller-owned client. Configure the client's timeouts
// and disable command retries (MaxRetries: -1), since an ambiguous reply could
// otherwise cause a single request to consume multiple tokens.
func NewRedisLimiter(client redis.Scripter) *RedisLimiter {
	return &RedisLimiter{client: client}
}

// Allow evaluates the bucket in one Redis round trip on an established connection.
func (r *RedisLimiter) Allow(ctx context.Context, agentID string, now time.Time, limits Limits) (Decision, error) {
	if err := limits.validate(); err != nil {
		return Decision{}, err
	}

	// EVAL avoids the extra round trip after startup or a SCRIPT FLUSH.
	values, err := r.client.Eval(ctx, tokenBucketLua, []string{"agentpay:ratelimit:v1:" + agentID},
		now.UnixMicro(), limits.Rate, limits.Burst).Int64Slice()
	if err != nil {
		return Decision{}, fmt.Errorf("evaluate Redis token bucket: %w", err)
	}
	if len(values) != 3 {
		return Decision{}, fmt.Errorf("unexpected Redis token bucket response with %d values, want 3", len(values))
	}
	return Decision{
		Allowed:    values[0] == 1,
		Limit:      limits.Burst,
		Remaining:  values[1],
		ResetAfter: time.Duration(values[2]) * time.Microsecond,
	}, nil
}
