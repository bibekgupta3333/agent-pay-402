package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

// MaxBodyBytes is the request body limit (api-design.md §1.1).
const MaxBodyBytes = 1 << 20

// Admin is what the admin handler needs; *Service satisfies it.
type Admin interface {
	Create(ctx context.Context, name string) (Created, error)
	List(ctx context.Context, q ListQuery) (Page, error)
	GetDetail(ctx context.Context, id string) (Detail, error)
	SetStatus(ctx context.Context, id string, s Status, ifMatch *int) (Agent, error)
}

// AgentJSON is the agent identity used by list, create, and status updates.
type AgentJSON struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Status        Status `json:"status"`
	Version       int    `json:"version"`
	WalletAddress string `json:"wallet_address"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// BudgetJSON is the operator's lifetime budget view in atomic USDC units.
type BudgetJSON struct {
	Limit     money.Amount `json:"limit"`
	Reserved  money.Amount `json:"reserved"`
	Spent     money.Amount `json:"spent"`
	Available money.Amount `json:"available"`
}

// DetailJSON is the GET response for one agent.
type DetailJSON struct {
	AgentJSON
	Budget         BudgetJSON             `json:"budget"`
	Policy         policy.Policy          `json:"policy"`
	RecentPayments []store.PaymentSummary `json:"recent_payments"`
}

// CreatedJSON is the 201 body of POST /v1/admin/agents: the only response that ever holds
// the API key (D-20).
type CreatedJSON struct {
	Agent         AgentJSON `json:"agent"`
	WalletAddress string    `json:"wallet_address"`
	APIKey        string    `json:"api_key"`
}

// ListJSON is the list envelope (api-design.md §1.6).
type ListJSON struct {
	Data       []AgentJSON `json:"data"`
	NextCursor *string     `json:"next_cursor"`
}

// timeLayout is RFC 3339 UTC with milliseconds (api-design.md §1.1).
const timeLayout = "2006-01-02T15:04:05.000Z07:00"

// View renders a for the API. Pure.
func View(a Agent) AgentJSON {
	return AgentJSON{
		ID: a.ID, Name: a.Name, Status: a.Status, Version: a.Version, WalletAddress: a.WalletAddress,
		CreatedAt: a.CreatedAt.UTC().Format(timeLayout), UpdatedAt: a.UpdatedAt.UTC().Format(timeLayout),
	}
}

// Handler serves the admin agent routes (api-design.md §3).
type Handler struct {
	svc Admin
}

// NewHandler panics on a nil service (a wiring bug).
func NewHandler(svc Admin) *Handler {
	if svc == nil {
		panic("agent.NewHandler: nil Admin")
	}
	return &Handler{svc: svc}
}

// Register mounts the agent routes on the /v1/admin group.
func (h *Handler) Register(admin *gin.RouterGroup) {
	admin.POST("/agents", h.Create)
	admin.GET("/agents", h.List)
	admin.GET("/agents/:id", h.Get)
	admin.PATCH("/agents/:id", h.Patch)
}

type createRequest struct {
	Name *string `json:"name"`
}

// Create makes an agent with a wallet and returns its API key, once.
func (h *Handler) Create(c *gin.Context) {
	var req createRequest
	if err := decodeJSON(c, &req); err != nil {
		httpapi.Abort(c, err)
		return
	}
	if req.Name == nil {
		httpapi.Abort(c, fieldError("name", "required"))
		return
	}
	created, err := h.svc.Create(c.Request.Context(), *req.Name)
	if err != nil {
		httpapi.Abort(c, mapError(err))
		return
	}
	// The body holds a secret: no cache may keep it.
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, CreatedJSON{
		Agent:         View(created.Agent),
		WalletAddress: created.Agent.WalletAddress,
		APIKey:        created.APIKey.Reveal(), // D-20: the one place the key is revealed
	})
}

// List returns one page of agents, newest first: ?limit= (default 50, max 200), ?cursor=,
// ?status=active|paused, ?q= (name prefix).
func (h *Handler) List(c *gin.Context) {
	q, err := parseListQuery(c)
	if err != nil {
		httpapi.Abort(c, err)
		return
	}
	page, err := h.svc.List(c.Request.Context(), q)
	if err != nil {
		httpapi.Abort(c, mapError(err))
		return
	}
	out := ListJSON{Data: make([]AgentJSON, 0, len(page.Agents))}
	for _, a := range page.Agents {
		out.Data = append(out.Data, View(a))
	}
	if page.Next != nil {
		next := EncodeCursor(*page.Next)
		out.NextCursor = &next
	}
	c.JSON(http.StatusOK, out)
}

// Get returns the admin detail projection, or 404.
func (h *Handler) Get(c *gin.Context) {
	detail, err := h.svc.GetDetail(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpapi.Abort(c, mapError(err))
		return
	}
	c.JSON(http.StatusOK, DetailJSON{
		AgentJSON:      View(detail.Agent),
		Budget:         BudgetJSON(detail.Budget),
		Policy:         detail.Policy,
		RecentPayments: detail.RecentPayments,
	})
}

type patchRequest struct {
	Status *string `json:"status"`
}

// Patch pauses or resumes an agent: {"status": "paused"|"active"}, optional If-Match: <version>.
func (h *Handler) Patch(c *gin.Context) {
	var req patchRequest
	if err := decodeJSON(c, &req); err != nil {
		httpapi.Abort(c, err)
		return
	}
	if req.Status == nil {
		httpapi.Abort(c, fieldError("status", "required"))
		return
	}
	st, err := ParseStatus(*req.Status)
	if err != nil {
		httpapi.Abort(c, fieldError("status", "must be active or paused"))
		return
	}
	ifMatch, err := parseIfMatch(c.GetHeader("If-Match"))
	if err != nil {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "If-Match must be an agent version number"))
		return
	}
	a, err := h.svc.SetStatus(c.Request.Context(), c.Param("id"), st, ifMatch)
	if err != nil {
		httpapi.Abort(c, mapError(err))
		return
	}
	c.JSON(http.StatusOK, View(a))
}

// parseListQuery reads and validates the list query parameters.
func parseListQuery(c *gin.Context) (ListQuery, error) {
	q := ListQuery{Limit: DefaultLimit, NamePrefix: c.Query("q")}
	if v, ok := c.GetQuery("limit"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxLimit {
			return ListQuery{}, fieldError("limit", "must be an integer from 1 to 200")
		}
		q.Limit = n
	}
	if v, ok := c.GetQuery("status"); ok {
		st, err := ParseStatus(v)
		if err != nil {
			return ListQuery{}, fieldError("status", "must be active or paused")
		}
		q.Status = st
	}
	if err := ValidateNamePrefix(q.NamePrefix); err != nil {
		return ListQuery{}, fieldError("q", "at most 64 characters of UTF-8 without control characters")
	}
	if v, ok := c.GetQuery("cursor"); ok {
		cur, err := DecodeCursor(v)
		if err != nil {
			return ListQuery{}, fieldError("cursor", "not a cursor this API issued")
		}
		q.After = &cur
	}
	return q, nil
}

// parseIfMatch accepts an empty header (no check), a version number, or a quoted one
// (ETag style). Pure.
func parseIfMatch(h string) (*int, error) {
	h = strings.TrimSpace(h)
	if h == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(strings.Trim(h, `"`))
	if err != nil || n < 1 {
		return nil, errors.New("bad If-Match")
	}
	return &n, nil
}

// decodeJSON reads exactly one JSON object of at most MaxBodyBytes, refusing unknown fields
// (api-design.md §1.1).
func decodeJSON(c *gin.Context, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, MaxBodyBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return httpapi.NewError(httpapi.CodePayloadTooLarge, "request body over 1 MiB")
	}
	if err != nil {
		return httpapi.NewError(httpapi.CodeInvalidRequest, "could not read the request body")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return httpapi.NewError(httpapi.CodeInvalidRequest, "body must be a JSON object with known fields")
	}
	// Anything after the object, even a stray "}", is refused: only io.EOF may follow.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return httpapi.NewError(httpapi.CodeInvalidRequest, "body must hold a single JSON object")
	}
	return nil
}

func fieldError(field, msg string) *httpapi.Error {
	e := httpapi.NewError(httpapi.CodeInvalidRequest, field+": "+msg)
	e.Errors = []httpapi.FieldError{{Field: field, Message: msg}}
	return e
}

// mapError turns service errors into API errors (D-33); anything unknown is a 500.
func mapError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return httpapi.NewError(httpapi.CodeNotFound, "no such agent")
	case errors.Is(err, ErrInvalidName):
		return fieldError("name", "1 to 64 characters, no control characters or surrounding spaces")
	case errors.Is(err, ErrNameTaken):
		return fieldError("name", "already taken")
	case errors.Is(err, ErrVersionConflict):
		return httpapi.NewError(httpapi.CodeVersionConflict, "the agent changed; reload it and retry")
	default:
		return httpapi.Internal(err)
	}
}
