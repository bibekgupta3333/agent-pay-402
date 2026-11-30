//go:build integration

package ratelimit

import (
	"context"
	"crypto/rand"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestTokenBucketLua(t *testing.T) {
	client := testRedis(t)
	agentID := rand.Text()
	t.Run("decisions", func(t *testing.T) {
		checkTokenBucket(t, NewRedisLimiter(client), agentID)
		ttl, err := client.PTTL(t.Context(), "agentpay:ratelimit:v1:"+agentID).Result()
		if err != nil || ttl <= 0 || ttl > 3*time.Second {
			t.Fatalf("bucket TTL = %v, %v, want positive TTL of at most 3s", ttl, err)
		}
	})
	t.Run("concurrent requests", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		var admitted atomic.Uint32
		var requests sync.WaitGroup
		agentID := rand.Text()
		now := time.Unix(1_800_000_000, 123_456_000)
		limits := Limits{Rate: 1, Burst: 8}
		// Separate instances must still share the same bucket.
		limiters := []*RedisLimiter{NewRedisLimiter(client), NewRedisLimiter(client)}
		for i := range 32 {
			requests.Go(func() {
				decision, err := limiters[i%len(limiters)].Allow(ctx, agentID, now, limits)
				if err != nil {
					t.Errorf("Allow: %v", err)
				} else if decision.Allowed {
					admitted.Add(1)
				}
			})
		}
		requests.Wait()
		if got := admitted.Load(); got != limits.Burst {
			t.Fatalf("admitted %d requests, want %d", got, limits.Burst)
		}
	})
}

func testRedis(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("REDIS_URL")
	if url == "" {
		t.Skip("REDIS_URL is not set")
	}
	options, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal("invalid REDIS_URL")
	}
	options.MaxRetries = -1
	options.ContextTimeoutEnabled = true
	client := redis.NewClient(options)
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}
