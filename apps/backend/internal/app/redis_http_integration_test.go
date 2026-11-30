//go:build integration

package app

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/cache"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestCatalogRedisHitAndPostgresFallback(t *testing.T) {
	rawURL := os.Getenv("REDIS_URL")
	if rawURL == "" {
		t.Skip("REDIS_URL is not set")
	}
	opts, err := redis.ParseURL(rawURL)
	if err != nil {
		t.Fatal("invalid REDIS_URL")
	}
	opts.ContextTimeoutEnabled = true
	opts.MaxRetries = -1
	client := redis.NewClient(opts)
	t.Cleanup(func() {
		if err := client.Close(); err != nil && !errors.Is(err, redis.ErrClosed) {
			t.Error(err)
		}
	})
	db := storetest.MigratedDB(t)
	repo := &countingPostgresCatalog{Repository: catalog.NewPostgresRepository(db)}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	gatewayBase := "http://gw.test/" + rand.Text()
	api := newRedisHTTPTestRouter(t, Deps{
		Config:  config.Config{GatewayPublicURL: gatewayBase},
		Clock:   clock.System{},
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Catalog: repo, CatalogCache: cache.NewRedisCache(client),
	})
	first := call(api, "/v1/services", agentAuth)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), gatewayBase+"/paid/market-data") {
		t.Fatalf("catalog from Postgres: %d %s", first.Code, first.Body)
	}
	second := call(api, "/v1/services", agentAuth)
	if second.Code != http.StatusOK || second.Body.String() != first.Body.String() || repo.lists != 1 {
		t.Fatalf("catalog cache hit: %d %s, Postgres reads = %d", second.Code, second.Body, repo.lists)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	fallback := call(api, "/v1/services", agentAuth)
	if fallback.Code != http.StatusOK || fallback.Body.String() != first.Body.String() || repo.lists != 2 {
		t.Fatalf("catalog during Redis outage: %d %s, Postgres reads = %d", fallback.Code, fallback.Body, repo.lists)
	}
}

type countingPostgresCatalog struct {
	catalog.Repository
	lists int
}

func (r *countingPostgresCatalog) List(ctx context.Context) ([]catalog.Service, error) {
	r.lists++
	return r.Repository.List(ctx)
}
