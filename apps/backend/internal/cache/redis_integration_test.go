//go:build integration

package cache

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
)

func TestCatalogCacheHit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := testRedis(t)
	c := NewRedisCache(client)
	key := CatalogKey + ":" + rand.Text()

	if _, hit, err := c.Get(ctx, key); hit || err != nil {
		t.Fatalf("fresh key: hit = %v, err = %v", hit, err)
	}
	const catalog = `[{"id":"market-data"}]`
	loads := 0
	load := func(context.Context) ([]byte, error) {
		loads++
		return []byte(catalog), nil
	}

	wall := clock.System{}
	before := wall.Now()
	for range 2 {
		got, err := ReadThrough(ctx, c, key, CatalogTTL, load)
		if err != nil || string(got) != catalog {
			t.Fatalf("ReadThrough: got %q, %v, want %s", got, err, catalog)
		}
	}
	if loads != 1 {
		t.Fatalf("source called %d times, want 1", loads)
	}

	ttl, err := client.PTTL(ctx, redisPrefix+key).Result()
	if err != nil || ttl <= 0 || ttl > 60*time.Second || ttl < 60*time.Second-wall.Now().Sub(before)-time.Millisecond {
		t.Fatalf("catalog TTL = %v, %v, want approximately 60s", ttl, err)
	}
}

func TestCatalogFallsThroughWhenRedisDown(t *testing.T) {
	ctx := t.Context()
	client := testRedis(t)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	c := NewRedisCache(client)

	if _, hit, err := c.Get(ctx, CatalogKey); hit || !errors.Is(err, redis.ErrClosed) {
		t.Fatalf("Get on closed client: hit = %v, err = %v", hit, err)
	}
	const catalog = `[]`
	loads := 0
	got, err := ReadThrough(ctx, c, CatalogKey, CatalogTTL, func(context.Context) ([]byte, error) {
		loads++
		return []byte(catalog), nil
	})
	if err != nil || string(got) != catalog || loads != 1 {
		t.Fatalf("ReadThrough on closed client: got %q, %v, source calls = %d", got, err, loads)
	}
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
	options.ContextTimeoutEnabled = true
	client := redis.NewClient(options)
	t.Cleanup(func() {
		if err := client.Close(); err != nil && !errors.Is(err, redis.ErrClosed) {
			t.Error(err)
		}
	})
	return client
}
