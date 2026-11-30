//go:build integration

package statsapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/statsapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestStatsOverview(t *testing.T) {
	ctx := t.Context()
	db := storetest.MigratedDB(t)
	today := time.Date(2026, time.November, 29, 0, 0, 0, 0, time.UTC)
	clk := clock.NewFake(today.Add(time.Hour).In(time.FixedZone("UTC-05", -5*60*60)))
	cache := &testCache{values: map[string][]byte{}}
	h := statsapi.NewHandler(db, clk, cache)
	router := httpapi.NewRouter(httpapi.Deps{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: clk, Ready: httpapi.NewReadiness(),
		Auth: httpapi.NewAuthenticator(agent.NewPostgresRepository(db), config.NewSecret([]byte("test-admin"))),
	})
	h.Register(router.Admin)
	var agentID string
	if err := db.QueryRow(ctx, "INSERT INTO agents(name) VALUES ('stats-active') RETURNING id::text").Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO agents(name, status) VALUES ('stats-paused', 'paused')"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		key, state       string
		amount           int64
		created, settled time.Time
	}{
		{"same-day", "SETTLED", 999999999999999999, today, today},
		{"previous-day", "SETTLED", 999999999999999999, today.AddDate(0, 0, -3), today},
		{"failed", "FAILED", 1, today, time.Time{}},
		{"unknown", "UNKNOWN", 1, today, time.Time{}},
		{"denied", "DENIED", 1, today, time.Time{}},
		{"old", "SETTLED", 5, today.AddDate(0, 0, -3), today.AddDate(0, 0, -3)},
		{"tomorrow", "SETTLED", 5, today.AddDate(0, 0, 1), today.AddDate(0, 0, 1)},
	} {
		var settledAt *time.Time
		if !p.settled.IsZero() {
			settledAt = &p.settled
		}
		if _, err := db.Exec(ctx, `
INSERT INTO payments (agent_id, service_id, idempotency_key, state, request, amount,
                      network, asset, pay_to, payer, nonce, signed_payload, valid_before, created_at, settled_at)
VALUES ($1, '0193a0b1-1111-7000-8000-000000000001', $2, $3, '{}', $4,
        'eip155:84532', '', '', '', sha256(convert_to($2, 'UTF8')), '{}', $5, $5, $6)`,
			agentID, p.key, p.state, p.amount, p.created, settledAt); err != nil {
			t.Fatalf("insert %s: %v", p.key, err)
		}
	}

	const overview = "/v1/admin/stats/overview"
	const volume = "/v1/admin/stats/volume"
	requireStatsProblem(t, get(router, overview, ""), 401, httpapi.CodeUnauthenticated)
	for _, path := range []string{overview + "?days=0", volume + "?days=91", volume + "?days=1.5", overview + "?days="} {
		requireStatsProblem(t, get(router, path, "test-admin"), 400, httpapi.CodeInvalidRequest)
	}
	const wantOverview = `{"days":2,"volume":"1999999999999999998","tx_count":4,"success_rate_bps":5000,"active_agents":1,"registered_agents":2,"blocked_count":1,"unknown_count":1}`
	const wantVolume = `[{"date":"2026-11-28","volume":"0","tx_count":0},{"date":"2026-11-29","volume":"1999999999999999998","tx_count":2}]`
	requireStatsJSON(t, get(router, overview+"?days=2", "test-admin"), wantOverview)
	requireStatsJSON(t, get(router, volume+"?days=2", "test-admin"), wantVolume)
	if cache.sets != 2 || cache.ttl != 30*time.Second || len(cache.values) != 2 {
		t.Fatalf("cache fills = %d, ttl = %v, entries = %d", cache.sets, cache.ttl, len(cache.values))
	}

	if _, err := db.Exec(ctx, "UPDATE agents SET status = 'paused'"); err != nil {
		t.Fatal(err)
	}
	requireStatsJSON(t, get(router, overview+"?days=2", "test-admin"), wantOverview)
	if err := h.Refresh(ctx, 2); err != nil {
		t.Fatal(err)
	}
	const refreshed = `{"days":2,"volume":"1999999999999999998","tx_count":4,"success_rate_bps":5000,"active_agents":0,"registered_agents":2,"blocked_count":1,"unknown_count":1}`
	requireStatsJSON(t, get(router, overview+"?days=2", "test-admin"), refreshed)
	if cache.sets != 4 {
		t.Fatalf("fills after refresh = %d, want 4", cache.sets)
	}

	for key := range cache.values {
		cache.values[key] = []byte("bad cache entry")
	}
	requireStatsJSON(t, get(router, volume+"?days=2", "test-admin"), wantVolume)

	cache.unavailable = true
	requireStatsJSON(t, get(router, overview+"?days=2", "test-admin"), refreshed)
	requireStatsJSON(t, get(router, volume+"?days=2", "test-admin"), wantVolume)
	cache.unavailable = false
	requireStatsJSON(t, get(router, volume+"?days=1", "test-admin"),
		`[{"date":"2026-11-29","volume":"1999999999999999998","tx_count":2}]`)
	clk.Set(today.AddDate(0, 0, 1))
	requireStatsJSON(t, get(router, volume+"?days=1", "test-admin"), `[{"date":"2026-11-30","volume":"5","tx_count":1}]`)

	rec := get(router, volume, "test-admin")
	var points []statsapi.DailyVolume
	if err := json.Unmarshal(rec.Body.Bytes(), &points); err != nil || rec.Code != 200 || len(points) != 7 {
		t.Fatalf("default UTC range: %d %s %v", rec.Code, rec.Body, err)
	}
}

type testCache struct {
	values      map[string][]byte
	ttl         time.Duration
	sets        int
	unavailable bool
}

func (c *testCache) Get(_ context.Context, key string) ([]byte, bool, error) {
	if c.unavailable {
		return nil, false, errors.New("cache offline")
	}
	value, hit := c.values[key]
	return value, hit, nil
}

func (c *testCache) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	if c.unavailable {
		return errors.New("cache offline")
	}
	c.values[key], c.ttl = value, ttl
	c.sets++
	return nil
}

func get(router http.Handler, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func requireStatsProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code httpapi.Code) {
	t.Helper()
	var problem httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || rec.Code != status ||
		problem.Code != code || rec.Header().Get("Content-Type") != httpapi.ProblemContentType {
		t.Fatalf("want %d %s, got %d %s %v", status, code, rec.Code, rec.Body, err)
	}
}

func requireStatsJSON(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(rec.Body.Bytes(), &gotValue); err != nil {
		t.Fatalf("invalid JSON: %v, %s", err, rec.Body)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" || !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("want 200 %s, got %d %s", want, rec.Code, rec.Body)
	}
}
