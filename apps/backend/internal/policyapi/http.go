package policyapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
)

const maxRequestBytes = 1 << 20

// Handler serves policy reads and replacements.
type Handler struct {
	db    Querier
	clock clock.Clock
}

// NewHandler constructs an admin policy handler with an explicit clock.
func NewHandler(db Querier, clk clock.Clock) *Handler {
	if db == nil || clk == nil {
		panic("policyapi.NewHandler: database and clock are required")
	}
	return &Handler{db: db, clock: clk}
}

// Register mounts both endpoints on an admin-authenticated group.
func (h *Handler) Register(admin *gin.RouterGroup) {
	admin.GET("/agents/:id/policy", h.Get)
	admin.PUT("/agents/:id/policy", h.Put)
}

// Get returns the current policy for the target agent.
func (h *Handler) Get(c *gin.Context) {
	agentID := c.Param("id")
	if !ids.Valid(agentID) {
		writePolicyError(c, pgx.ErrNoRows)
		return
	}
	record, err := Read(c.Request.Context(), h.db, agentID)
	if err != nil {
		writePolicyError(c, err)
		return
	}
	writePolicy(c, record)
}

// Put replaces the target agent’s complete policy.
func (h *Handler) Put(c *gin.Context) {
	agentID := c.Param("id")
	if !ids.Valid(agentID) {
		writePolicyError(c, pgx.ErrNoRows)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpapi.Abort(c, httpapi.NewError(httpapi.CodePayloadTooLarge, "policy request exceeds 1 MiB"))
			return
		}
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "could not read policy request"))
		return
	}
	var rules policy.Policy
	if err := json.Unmarshal(body, &rules); err != nil {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "expected a policy object with optional per_purchase_max and daily_limit atomic-unit strings"))
		return
	}
	record, err := Replace(c.Request.Context(), h.db, agentID, rules, h.clock.Now())
	if err != nil {
		writePolicyError(c, err)
		return
	}
	writePolicy(c, record)
}

func writePolicy(c *gin.Context, record Record) {
	c.Header("ETag", strconv.Quote(strconv.Itoa(record.Version)))
	c.JSON(http.StatusOK, record.Rules)
}

func writePolicyError(c *gin.Context, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such agent policy"))
		return
	}
	httpapi.Abort(c, httpapi.Internal(err))
}
