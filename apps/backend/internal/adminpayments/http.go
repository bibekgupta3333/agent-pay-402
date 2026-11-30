// Package adminpayments exposes the operator's read-only payment views.
package adminpayments

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

type Handler struct{ db *pgxpool.Pool }

// NewHandler constructs the admin payment read handlers.
func NewHandler(db *pgxpool.Pool) *Handler {
	if db == nil {
		panic("adminpayments.NewHandler: database is required")
	}
	return &Handler{db: db}
}

// Register mounts read-only routes on the admin-authenticated group.
func (h *Handler) Register(admin *gin.RouterGroup) {
	admin.GET("/payments", h.list)
	admin.GET("/payments/:id", h.detail)
	admin.GET("/payments/:id/events", func(c *gin.Context) { withPayment(c, h.db, readEvents) })
	admin.GET("/payments/:id/ledger", func(c *gin.Context) { withPayment(c, h.db, readLedger) })
}

func (h *Handler) list(c *gin.Context) {
	query, err := parseFilter(c.Request.URL.RawQuery)
	if err != nil {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, err.Error()))
		return
	}
	result, err := listPayments(c.Request.Context(), h.db, query)
	write(c, result, err)
}

func (h *Handler) detail(c *gin.Context) {
	withPayment(c, h.db, readDetail)
}

func write(c *gin.Context, result any, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such payment"))
		return
	}
	if err != nil {
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	body, err := json.Marshal(result)
	if err != nil {
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}

func parseFilter(raw string) (filter, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return filter{}, errors.New("malformed query string")
	}
	for _, name := range []string{"state", "agent_id", "service_id", "from", "to", "limit", "cursor", "stats_observed"} {
		if len(values[name]) > 1 {
			return filter{}, errors.New(name + " may only be specified once")
		}
	}
	f := filter{limit: agent.DefaultLimit}
	if values.Has("stats_observed") {
		switch values.Get("stats_observed") {
		case "true":
			f.statsObserved = true
		case "false":
		default:
			return filter{}, errors.New("stats_observed must be true or false")
		}
	}
	if raw := values.Get("state"); raw != "" {
		state := payment.State(raw)
		switch state {
		case payment.StateCreated, payment.StateApproved, payment.StateDenied, payment.StateReserved, payment.StateSigned,
			payment.StateSubmitted, payment.StateSettled, payment.StateFailed, payment.StateUnknown:
			f.state = &state
		default:
			return filter{}, errors.New("invalid payment state")
		}
	}
	if raw := values.Get("agent_id"); raw != "" {
		if !ids.Valid(raw) {
			return filter{}, errors.New("agent_id must be a UUID")
		}
		f.agentID = &raw
	}
	if raw := values.Get("service_id"); raw != "" {
		if !ids.Valid(raw) {
			return filter{}, errors.New("service_id must be a UUID")
		}
		f.serviceID = &raw
	}
	f.from, err = parseDate(values.Get("from"))
	if err != nil {
		return filter{}, errors.New("from must be an RFC 3339 timestamp")
	}
	f.to, err = parseDate(values.Get("to"))
	if err != nil {
		return filter{}, errors.New("to must be an RFC 3339 timestamp")
	}
	if f.from != nil && f.to != nil && !f.to.After(*f.from) {
		return filter{}, errors.New("to must be later than from")
	}
	if raw := values.Get("limit"); raw != "" {
		f.limit, err = strconv.Atoi(raw)
		if err != nil || f.limit < 1 || f.limit > agent.MaxLimit {
			return filter{}, errors.New("limit must be an integer from 1 to 200")
		}
	}
	if raw := values.Get("cursor"); raw != "" {
		cursor, err := agent.DecodeCursor(raw)
		if err != nil {
			return filter{}, err
		}
		f.after = &cursor
	}
	return f, nil
}

func parseDate(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	at, err := time.Parse(time.RFC3339, raw)
	return &at, err
}
