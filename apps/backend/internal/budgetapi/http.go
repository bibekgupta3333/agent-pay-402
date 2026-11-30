// Package budgetapi serves the agent budget and admin funding endpoints.
package budgetapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

const maxRequestBytes = 1 << 20

// Claims is the generic D-15 claim and completion contract.
type Claims interface {
	Begin(context.Context, string, string, [sha256.Size]byte) (idempotency.Claim, error)
	Complete(context.Context, pgx.Tx, string, string, string, idempotency.Response) error
}

// Handler serves budget reads and atomic funding.
type Handler struct {
	db      *store.Store
	budgets *budget.Repository
	claims  Claims
	clock   clock.Clock
}

// NewHandler constructs the handlers with the system clock.
func NewHandler(db *store.Store, budgets *budget.Repository, claims Claims) *Handler {
	return NewHandlerWithClock(db, budgets, claims, clock.System{})
}

// NewHandlerWithClock constructs the handlers with a clock for the daily budget projection.
func NewHandlerWithClock(db *store.Store, budgets *budget.Repository, claims Claims, clk clock.Clock) *Handler {
	if db == nil || budgets == nil || claims == nil || clk == nil {
		panic("budgetapi.NewHandlerWithClock: store, budget repository, claims and clock are required")
	}
	return &Handler{db: db, budgets: budgets, claims: claims, clock: clk}
}

// Register mounts the endpoints on the existing agent-authenticated and admin-authenticated groups.
func (h *Handler) Register(agent, admin *gin.RouterGroup) {
	agent.GET("/budget", h.Get)
	admin.POST("/agents/:id/fund", h.Fund)
}

type budgetView struct {
	AgentID   string              `json:"agent_id"`
	Status    httpapi.AgentStatus `json:"status"`
	Limit     money.Amount        `json:"limit"`
	Reserved  money.Amount        `json:"reserved"`
	Spent     money.Amount        `json:"spent"`
	Available money.Amount        `json:"available"`
	Daily     *dailyBudget        `json:"daily"`
}

type dailyBudget struct {
	Limit    money.Amount `json:"limit"`
	Used     money.Amount `json:"used"`
	ResetsAt time.Time    `json:"resets_at"`
}

// readBudget projects the budget and daily cap from one database snapshot.
func readBudget(ctx context.Context, db policyapi.Querier, agentID string, at time.Time) (budgetView, error) {
	current, err := policyapi.ReadContext(ctx, db, agentID, at)
	if err != nil {
		return budgetView{}, err
	}
	view := budgetView{
		AgentID: agentID, Status: httpapi.AgentStatus(current.Status),
		Limit: current.Budget.Limit, Reserved: current.Budget.Reserved,
		Spent: current.Budget.Spent, Available: current.Budget.Available,
	}
	if current.Rules.DailyLimit != nil {
		view.Daily = &dailyBudget{Limit: *current.Rules.DailyLimit, Used: current.Usage.Today, ResetsAt: current.DayResetsAt}
	}
	return view, nil
}

// Get returns the authenticated agent's current budget.
func (h *Handler) Get(c *gin.Context) {
	principal, ok := httpapi.PrincipalFrom(c)
	if !ok {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeUnauthenticated, "agent identity is required"))
		return
	}
	view, err := readBudget(c.Request.Context(), h.db.Pool(), principal.AgentID, h.clock.Now())
	if err != nil {
		abortBudgetError(c, err)
		return
	}
	body, err := json.Marshal(view)
	if err != nil {
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}

// Fund applies one treasury transfer on the admin-authenticated route.
func (h *Handler) Fund(c *gin.Context) {
	agentID := c.Param("id")
	if !ids.Valid(agentID) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such agent"))
		return
	}
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) == 0 || (len(keys) == 1 && keys[0] == "") {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeIdempotencyKeyRequired, "Idempotency-Key is required"))
		return
	}
	if len(keys) != 1 || len(keys[0]) > 128 || strings.ContainsFunc(keys[0], func(r rune) bool {
		return r < ' ' || r > '~'
	}) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "Idempotency-Key must be 1 to 128 printable ASCII characters"))
		return
	}
	key := "fund/" + keys[0]

	amount, problem := readFundAmount(c)
	if problem != nil {
		httpapi.Abort(c, problem)
		return
	}
	ctx := c.Request.Context()
	canonical := []byte(`{"amount":"` + amount.String() + `"}`)
	hash := idempotency.HashRequest(c.Request.Method, c.Request.URL.Path, canonical)
	claim, err := h.claims.Begin(ctx, agentID, key, hash)
	switch {
	case errors.Is(err, idempotency.ErrConflict):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeIdempotencyConflict, "Idempotency-Key was already used with a different request"))
		return
	case errors.Is(err, idempotency.ErrInProgress):
		c.Header("Retry-After", strconv.FormatInt(int64(claim.RetryAfter/time.Second), 10))
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeRequestInProgress, "funding with this idempotency key is still in progress"))
		return
	case err != nil:
		abortBudgetError(c, err)
		return
	}
	if claim.Replay != nil {
		c.Header("Idempotent-Replayed", "true")
		c.Data(claim.Replay.StatusCode, "application/json", claim.Replay.Body)
		return
	}

	var response idempotency.Response
	err = h.db.WithTx(ctx, func(tx pgx.Tx) error {
		if err := h.budgets.Fund(ctx, tx, agentID, amount); err != nil {
			return err
		}
		view, err := readBudget(ctx, tx, agentID, h.clock.Now())
		if err != nil {
			return err
		}
		body, err := json.Marshal(view)
		if err != nil {
			return err
		}
		response = idempotency.Response{StatusCode: http.StatusOK, Body: body}
		// Completion checks the lease token. A stolen lease rolls back the fund and its postings.
		return h.claims.Complete(ctx, tx, agentID, key, claim.LeaseToken, response)
	})
	if err != nil {
		abortBudgetError(c, err)
		return
	}
	c.Data(response.StatusCode, "application/json", response.Body)
}

func readFundAmount(c *gin.Context) (money.Amount, *httpapi.Error) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return 0, httpapi.NewError(httpapi.CodePayloadTooLarge, "funding request exceeds 1 MiB")
		}
		return 0, httpapi.NewError(httpapi.CodeInvalidRequest, "could not read funding request")
	}
	invalid := &httpapi.Error{
		Code:   httpapi.CodeInvalidRequest,
		Detail: "funding requires a single amount field",
		Errors: []httpapi.FieldError{{Field: "amount", Message: "must be a positive atomic-unit string"}},
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return 0, invalid
	}
	if token, err := dec.Token(); err != nil || token != "amount" {
		return 0, invalid
	}
	var amount money.Amount
	if err := dec.Decode(&amount); err != nil || !amount.IsPositive() {
		return 0, invalid
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return 0, invalid
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return 0, invalid
	}
	return amount, nil
}

func abortBudgetError(c *gin.Context, err error) {
	var pgErr *pgconn.PgError
	// The claim insert is the first write; its agent foreign key handles unknown targets.
	missingAgent := errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "idempotency_keys_agent_id_fkey"
	if missingAgent || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, budget.ErrBudgetNotFound) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such agent budget"))
		return
	}
	httpapi.Abort(c, httpapi.Internal(err))
}
