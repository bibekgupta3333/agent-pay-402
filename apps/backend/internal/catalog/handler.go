package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// MerchantJSON is the merchant as the API shows it.
type MerchantJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ServiceJSON is a service as agents see it (api-design.md §2.1). upstream_url is never in it.
type ServiceJSON struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Method      string       `json:"method"`
	GatewayURL  string       `json:"gateway_url"`
	Price       money.Amount `json:"price"` // D-08: atomic units as a JSON string
	Network     string       `json:"network"`
	Asset       string       `json:"asset"`
	PayTo       string       `json:"pay_to"`
	Merchant    MerchantJSON `json:"merchant"`
}

// AdminServiceJSON is the admin view: the agent view plus where the gateway forwards to.
type AdminServiceJSON struct {
	ServiceJSON
	GatewayPath string `json:"gateway_path"`
	UpstreamURL string `json:"upstream_url"`
}

// ListJSON is the list envelope (api-design.md §1.6). The catalog is five seeded rows, so it is
// always one page and next_cursor is always null.
type ListJSON[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

// AgentView renders s for agents; gatewayBase is the gateway's public URL. Pure.
func AgentView(s Service, gatewayBase string) ServiceJSON {
	return ServiceJSON{
		ID:          s.ID,
		Name:        s.Name,
		Description: s.Description,
		Method:      s.Method,
		GatewayURL:  strings.TrimRight(gatewayBase, "/") + s.GatewayPath,
		Price:       s.Price,
		Network:     s.Network,
		Asset:       s.Asset,
		PayTo:       s.PayTo,
		Merchant:    MerchantJSON{ID: s.Merchant.ID, Name: s.Merchant.Name},
	}
}

// AdminView renders s for the admin API. Pure.
func AdminView(s Service, gatewayBase string) AdminServiceJSON {
	return AdminServiceJSON{ServiceJSON: AgentView(s, gatewayBase), GatewayPath: s.GatewayPath, UpstreamURL: s.UpstreamURL}
}

// Handler serves the read-only catalog (D-24). There are no write routes: the catalog changes
// only by migration.
type Handler struct {
	repo        Repository
	gatewayBase string
	listCache   ListCache
}

// NewHandler panics on a nil repository (a wiring bug). gatewayBase is the public base URL of
// the seller gateway, used to build each service's gateway_url.
func NewHandler(repo Repository, gatewayBase string) *Handler {
	if repo == nil {
		panic("catalog.NewHandler: nil Repository")
	}
	return &Handler{repo: repo, gatewayBase: gatewayBase}
}

// ListCache loads or returns the serialized agent-facing catalog response.
type ListCache func(ctx context.Context, load func(context.Context) ([]byte, error)) ([]byte, error)

// WithListCache configures the cache for the agent service list before registering routes.
func (h *Handler) WithListCache(cache ListCache) *Handler {
	h.listCache = cache
	return h
}

// Register mounts GET /v1/services, GET /v1/services/:id (agent key) and GET /v1/admin/services
// (admin token). Either group may be nil.
func (h *Handler) Register(agent, admin *gin.RouterGroup) {
	if agent != nil {
		agent.GET("/services", h.List)
		agent.GET("/services/:id", h.Get)
	}
	if admin != nil {
		admin.GET("/services", h.AdminList)
	}
}

// List returns every service in the agent view.
func (h *Handler) List(c *gin.Context) {
	ctx := c.Request.Context()
	var body []byte
	var err error
	if h.listCache != nil {
		body, err = h.listCache(ctx, h.loadList)
	} else {
		body, err = h.loadList(ctx)
	}
	if err != nil {
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

func (h *Handler) loadList(ctx context.Context) ([]byte, error) {
	services, err := h.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := ListJSON[ServiceJSON]{Data: make([]ServiceJSON, 0, len(services))}
	for _, s := range services {
		out.Data = append(out.Data, AgentView(s, h.gatewayBase))
	}
	return json.Marshal(out)
}

// Get returns one service in the agent view, or 404 not_found.
func (h *Handler) Get(c *gin.Context) {
	s, err := h.repo.Get(c.Request.Context(), c.Param("id"))
	switch {
	case errors.Is(err, ErrNotFound):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such service"))
		return
	case err != nil:
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	c.JSON(http.StatusOK, AgentView(s, h.gatewayBase))
}

// AdminList returns every service with its upstream URL.
func (h *Handler) AdminList(c *gin.Context) {
	services, err := h.repo.List(c.Request.Context())
	if err != nil {
		httpapi.Abort(c, httpapi.Internal(err))
		return
	}
	out := ListJSON[AdminServiceJSON]{Data: make([]AdminServiceJSON, 0, len(services))}
	for _, s := range services {
		out.Data = append(out.Data, AdminView(s, h.gatewayBase))
	}
	c.JSON(http.StatusOK, out)
}
