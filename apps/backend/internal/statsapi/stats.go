// Package statsapi serves the operator dashboard's SQL aggregates and cache refreshes.
package statsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

const (
	DefaultDays = 7
	MaxDays     = 90
	TTL         = 30 * time.Second
)

// Cache accepts the existing cache implementations without importing their package.
type Cache interface {
	Get(context.Context, string) ([]byte, bool, error)
	Set(context.Context, string, []byte, time.Duration) error
}

// Overview mirrors the dashboard's OverviewStats type.
type Overview struct {
	Days             int    `json:"days"`
	Volume           string `json:"volume"`
	TxCount          int64  `json:"tx_count"`
	SuccessRateBPS   int    `json:"success_rate_bps"`
	ActiveAgents     int64  `json:"active_agents"`
	RegisteredAgents int64  `json:"registered_agents"`
	BlockedCount     int64  `json:"blocked_count"`
	UnknownCount     int64  `json:"unknown_count"`
}

// DailyVolume is a UTC settlement bucket. Aggregate amounts are decimal unit strings.
type DailyVolume struct {
	Date    string `json:"date"`
	Volume  string `json:"volume"`
	TxCount int64  `json:"tx_count"`
}

type Handler struct {
	db    *pgxpool.Pool
	clock clock.Clock
	cache Cache
}

// NewHandler accepts a nil cache for direct reads from Postgres.
func NewHandler(db *pgxpool.Pool, clk clock.Clock, cache Cache) *Handler {
	if db == nil || clk == nil {
		panic("statsapi.NewHandler: database and clock are required")
	}
	return &Handler{db: db, clock: clk, cache: cache}
}

// Register mounts both stats endpoints on the admin-authenticated group.
func (h *Handler) Register(admin *gin.RouterGroup) {
	admin.GET("/stats/overview", func(c *gin.Context) { h.serve(c, "overview", h.overview) })
	admin.GET("/stats/volume", func(c *gin.Context) { h.serve(c, "volume", h.volume) })
}

type window struct {
	start, end time.Time
	days       int
}

func makeWindow(at time.Time, days int) window {
	year, month, day := at.UTC().Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	return window{start: today.AddDate(0, 0, 1-days), end: today.AddDate(0, 0, 1), days: days}
}

func (w window) key(kind string) string {
	return fmt.Sprintf("stats:%s:v1:%s:%d", kind, w.end.AddDate(0, 0, -1).Format(time.DateOnly), w.days)
}

type loader func(context.Context, window) (any, error)

func (h *Handler) serve(c *gin.Context, kind string, load loader) {
	values, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(values["days"]) > 1 {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "invalid stats query"))
		return
	}
	days := DefaultDays
	if values.Has("days") {
		days, err = strconv.Atoi(values.Get("days"))
		if err != nil || days < 1 || days > MaxDays {
			httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "days must be an integer from 1 to 90"))
			return
		}
	}
	ctx := c.Request.Context()
	w := makeWindow(h.clock.Now(), days)
	key := w.key(kind)
	if h.cache != nil {
		if body, hit, err := h.cache.Get(ctx, key); err == nil && hit && json.Valid(body) {
			c.Data(http.StatusOK, "application/json", body)
			return
		}
	}
	body, err := h.loadAndCache(ctx, key, w, load)
	if err != nil {
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}

func (h *Handler) loadAndCache(ctx context.Context, key string, w window, load loader) ([]byte, error) {
	value, err := load(ctx, w)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if h.cache != nil {
		_ = h.cache.Set(ctx, key, body, TTL) // SQL remains authoritative during cache outages.
	}
	return body, nil
}

// Refresh recomputes both cached responses for a dashboard range. A stats consumer
// can call it for the ranges it serves. Cache writes are best effort.
func (h *Handler) Refresh(ctx context.Context, days int) error {
	if days < 1 || days > MaxDays {
		return errors.New("stats: days must be from 1 to 90")
	}
	if h.cache == nil {
		return nil
	}
	w := makeWindow(h.clock.Now(), days)
	_, overviewErr := h.loadAndCache(ctx, w.key("overview"), w, h.overview)
	_, volumeErr := h.loadAndCache(ctx, w.key("volume"), w, h.volume)
	return errors.Join(overviewErr, volumeErr)
}

func (h *Handler) overview(ctx context.Context, w window) (any, error) {
	// Counts and success describe payments created in the window. Volume follows the
	// settlement timestamp so the chart and headline agree when settlement spans days.
	const query = `
WITH attempts AS (
    SELECT COUNT(*) AS total,
           COUNT(*) FILTER (WHERE state = 'SETTLED') AS settled,
           COUNT(*) FILTER (WHERE state = 'FAILED') AS failed,
           COUNT(*) FILTER (WHERE state = 'DENIED') AS blocked,
           COUNT(*) FILTER (WHERE state = 'UNKNOWN') AS unknown
    FROM payments WHERE created_at >= $1 AND created_at < $2
), volumes AS (
    SELECT COALESCE(SUM(amount), 0)::text AS volume
    FROM payments WHERE state = 'SETTLED' AND settled_at >= $1 AND settled_at < $2
), agents_now AS (
    SELECT COUNT(*) AS registered, COUNT(*) FILTER (WHERE status = 'active') AS active FROM agents
)
SELECT volume, total, COALESCE(div(settled::numeric * 10000, NULLIF(settled::numeric + failed, 0)), 0)::int,
       active, registered, blocked, unknown
FROM attempts CROSS JOIN volumes CROSS JOIN agents_now`
	result := Overview{Days: w.days}
	err := h.db.QueryRow(ctx, query, w.start, w.end).Scan(&result.Volume, &result.TxCount, &result.SuccessRateBPS,
		&result.ActiveAgents, &result.RegisteredAgents, &result.BlockedCount, &result.UnknownCount)
	return result, err
}

func (h *Handler) volume(ctx context.Context, w window) (any, error) {
	const query = `
WITH volume AS (
    SELECT (settled_at AT TIME ZONE 'UTC')::date AS day, SUM(amount) AS amount, COUNT(*) AS tx_count
    FROM payments
    WHERE state = 'SETTLED' AND settled_at >= $1 AND settled_at < $2
    GROUP BY day
)
SELECT to_char((($1::timestamptz AT TIME ZONE 'UTC')::date + offset_day), 'YYYY-MM-DD'),
       COALESCE(volume.amount, 0)::text, COALESCE(volume.tx_count, 0)
FROM generate_series(0, $3::int - 1) AS days(offset_day)
LEFT JOIN volume ON volume.day = (($1::timestamptz AT TIME ZONE 'UTC')::date + offset_day)
ORDER BY offset_day`
	rows, err := h.db.Query(ctx, query, w.start, w.end, w.days)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DailyVolume])
}
