package cache

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
)

func TestMemoryCopiesAndExpiresValues(t *testing.T) {
	clock := clock.NewFake(time.Unix(0, 0))
	cache := NewMemory(clock)
	ctx := t.Context()
	value := []byte("catalog")
	if err := cache.Set(ctx, CatalogKey, value, CatalogTTL); err != nil {
		t.Fatal(err)
	}
	value[0] = 'X'
	got, hit, err := cache.Get(ctx, CatalogKey)
	if err != nil || !hit || string(got) != "catalog" {
		t.Fatalf("Get: got %q, %v, %v", got, hit, err)
	}
	got[0] = 'Y'
	got, hit, err = cache.Get(ctx, CatalogKey)
	if err != nil || !hit || string(got) != "catalog" {
		t.Fatalf("second Get: got %q, %v, %v", got, hit, err)
	}
	clock.Advance(CatalogTTL)
	if _, hit, err := cache.Get(ctx, CatalogKey); hit || err != nil {
		t.Fatalf("Get at expiry: hit = %v, err = %v", hit, err)
	}
}

func TestReadThroughReturnsSourceError(t *testing.T) {
	cache := NewMemory(clock.NewFake(time.Unix(0, 0)))
	ctx := t.Context()
	want := errors.New("source unavailable")
	got, err := ReadThrough(ctx, cache, CatalogKey, CatalogTTL, func(context.Context) ([]byte, error) {
		return nil, want
	})
	if got != nil || !errors.Is(err, want) {
		t.Fatalf("ReadThrough: got %q, %v, want source error", got, err)
	}
	if _, hit, err := cache.Get(ctx, CatalogKey); hit || err != nil {
		t.Fatalf("Get after a source error: hit = %v, err = %v", hit, err)
	}
}
