package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/cache"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ratelimit"
)

const redisCallTimeout = 50 * time.Millisecond

func (a *App) purchaseMiddleware() []gin.HandlerFunc {
	limiter := a.deps.PurchaseLimiter
	if limiter == nil {
		return nil
	}
	limits := ratelimit.Limits{Rate: a.deps.Config.RateLimitRate, Burst: a.deps.Config.RateLimitBurst}
	return []gin.HandlerFunc{func(c *gin.Context) {
		principal, ok := httpapi.PrincipalFrom(c)
		if !ok {
			httpapi.Abort(c, httpapi.NewError(httpapi.CodeUnauthenticated, "agent identity is required"))
			return
		}
		ctx := c.Request.Context()
		limitCtx, cancel := context.WithTimeout(ctx, redisCallTimeout)
		decision, err := limiter.Allow(limitCtx, principal.AgentID, a.deps.Clock.Now(), limits)
		cancel()
		if err != nil {
			a.metrics.RecordRateLimitFailOpen()
			a.deps.Log.WarnContext(ctx, "ratelimit_fail_open",
				"request_id", httpapi.RequestIDFrom(c), "agent_id", principal.AgentID, "err", err)
			c.Next()
			return
		}

		reset := decision.ResetAfter / time.Second
		if decision.ResetAfter%time.Second > 0 {
			reset++
		}
		c.Header("RateLimit-Limit", strconv.FormatUint(uint64(decision.Limit), 10))
		c.Header("RateLimit-Remaining", strconv.FormatInt(decision.Remaining, 10))
		c.Header("RateLimit-Reset", strconv.FormatInt(int64(reset), 10))
		if !decision.Allowed {
			c.Header("Retry-After", strconv.FormatInt(int64(max(1, reset)), 10))
			httpapi.Abort(c, httpapi.NewError(httpapi.CodeRateLimited, "agent purchase rate limit exceeded"))
			return
		}
		c.Next()
	}}
}

// catalogListCache scopes rendered responses to the gateway URL they contain.
func (a *App) catalogListCache() catalog.ListCache {
	if a.deps.CatalogCache == nil {
		return nil
	}
	c := boundedCache{Cache: a.deps.CatalogCache}
	key := cache.CatalogKey + ":" + strings.TrimRight(a.deps.Config.GatewayPublicURL, "/")
	return func(ctx context.Context, load func(context.Context) ([]byte, error)) ([]byte, error) {
		return cache.ReadThrough(ctx, c, key, cache.CatalogTTL, load)
	}
}

// Each Redis call gets a short deadline independent of the source query's context.
type boundedCache struct{ cache.Cache }

func (c boundedCache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, redisCallTimeout)
	defer cancel()
	return c.Cache.Get(ctx, key)
}

func (c boundedCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, redisCallTimeout)
	defer cancel()
	return c.Cache.Set(ctx, key, value, ttl)
}
