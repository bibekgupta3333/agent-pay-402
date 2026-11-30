package purchase

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

const maxRequestBytes = 1 << 20

// Handler maps the authenticated HTTP API onto the purchase service.
type Handler struct{ service API }

// API is the purchase service used by the HTTP transport.
type API interface {
	Create(context.Context, string, string, Request) (Payment, *UpstreamResponse, bool, error)
	Get(context.Context, string, string) (Payment, *UpstreamResponse, error)
}

// NewHandler panics on a missing service (a wiring bug).
func NewHandler(service API) *Handler {
	if service == nil {
		panic("purchase.NewHandler: nil Service")
	}
	return &Handler{service: service}
}

// Register mounts the purchase routes on the agent-authenticated group.
// beforeCreate middleware runs only on POST, before the purchase handler.
func (h *Handler) Register(agent *gin.RouterGroup, beforeCreate ...gin.HandlerFunc) {
	if agent == nil {
		return
	}
	agent.POST("/purchases", append(beforeCreate, h.Create)...)
	agent.GET("/purchases/:id", h.Get)
}

// Create claims the required key through Service before processor side effects.
func (h *Handler) Create(c *gin.Context) {
	principal, ok := httpapi.PrincipalFrom(c)
	if !ok {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeUnauthenticated, "agent identity is required"))
		return
	}
	key := c.GetHeader("Idempotency-Key")
	if key == "" {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeIdempotencyKeyRequired, "Idempotency-Key is required"))
		return
	}
	if !KeyValid(key) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "Idempotency-Key must be 1 to 128 printable ASCII characters"))
		return
	}
	var req Request
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpapi.Abort(c, httpapi.NewError(httpapi.CodePayloadTooLarge, "purchase request exceeds 1 MiB"))
			return
		}
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "invalid purchase request"))
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "purchase request must contain one JSON object"))
		return
	}
	payment, response, replayed, err := h.service.Create(c.Request.Context(), principal.AgentID, key, req)
	if replayed {
		c.Header("Idempotent-Replayed", "true")
	}
	var denied PolicyDeniedError
	switch {
	case errors.Is(err, ErrNotFound):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such service"))
		return
	case errors.Is(err, ErrInvalidRequest):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "invalid purchase request"))
		return
	case errors.Is(err, ErrPriceExceedsMax):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodePriceExceedsMax, "service price exceeds max_amount"))
		return
	case errors.Is(err, budget.ErrInsufficientBudget):
		problem := httpapi.NewError(httpapi.CodeInsufficientBudget, "agent budget cannot cover the purchase")
		problem.PaymentID = payment.ID
		httpapi.Abort(c, problem)
		return
	case errors.As(err, &denied):
		problem := httpapi.NewError(httpapi.CodePolicyDenied, "agent spending policy denied this purchase")
		problem.PaymentID, problem.Reason = payment.ID, denied.Reason
		httpapi.Abort(c, problem)
		return
	case errors.Is(err, ErrPaymentFailed):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodePaymentFailed, "payment could not be completed"))
		return
	case errors.Is(err, ErrIdempotencyConflict):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeIdempotencyConflict, "Idempotency-Key was already used with a different request"))
		return
	case errors.Is(err, ErrRequestInProgress):
		c.Header("Retry-After", "1")
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeRequestInProgress, "purchase with this idempotency key is still in progress"))
		return
	case err != nil:
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	c.JSON(payment.HTTPStatus(), Envelope{Payment: payment, Response: response})
}

// Get returns a purchase only to the agent that created it.
func (h *Handler) Get(c *gin.Context) {
	principal, ok := httpapi.PrincipalFrom(c)
	if !ok {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeUnauthenticated, "agent identity is required"))
		return
	}
	payment, response, err := h.service.Get(c.Request.Context(), principal.AgentID, c.Param("id"))
	if errors.Is(err, ErrNotFound) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such purchase"))
		return
	}
	if err != nil {
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	c.JSON(payment.HTTPStatus(), Envelope{Payment: payment, Response: response})
}
