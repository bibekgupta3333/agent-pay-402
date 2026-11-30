package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemoryTokenBucket(t *testing.T) {
	checkTokenBucket(t, &Memory{}, t.Name())
}

func TestInvalidLimits(t *testing.T) {
	for _, limiter := range []Limiter{&Memory{}, NewRedisLimiter(nil)} {
		for _, limits := range []Limits{{Rate: 1}, {Burst: 1}} {
			if _, err := limiter.Allow(t.Context(), t.Name(), time.Unix(1_800_000_000, 123_456_000), limits); !errors.Is(err, ErrInvalidLimits) {
				t.Fatalf("%T.Allow with %+v: got %v, want ErrInvalidLimits", limiter, limits, err)
			}
		}
	}
}

func checkTokenBucket(t *testing.T, limiter Limiter, agentID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	now := time.Unix(1_800_000_000, 123_456_000)
	limits := Limits{Rate: 3, Burst: 9}
	const refill = 333334 * time.Microsecond

	check := func(id string, offset time.Duration, allowed bool, remaining int64, reset time.Duration) {
		t.Helper()
		want := Decision{Allowed: allowed, Limit: limits.Burst, Remaining: remaining, ResetAfter: reset}
		got, err := limiter.Allow(ctx, id, now.Add(offset), limits)
		if err != nil || got != want {
			t.Fatalf("Allow at %v: got (%+v, %v), want %+v", offset, got, err, want)
		}
	}

	for remaining := int64(limits.Burst) - 1; remaining > 0; remaining-- {
		check(agentID, 0, true, remaining, 0)
	}
	check(agentID, 0, true, 0, refill)
	check(agentID, 0, false, 0, refill)
	check(agentID+"-other", 0, true, int64(limits.Burst)-1, 0)
	check(agentID, -time.Second, false, 0, time.Second+refill)
	check(agentID, refill-time.Microsecond, false, 0, time.Microsecond)
	check(agentID, refill, true, 0, refill-time.Microsecond)
	check(agentID, time.Hour, true, int64(limits.Burst)-1, 0)
}
