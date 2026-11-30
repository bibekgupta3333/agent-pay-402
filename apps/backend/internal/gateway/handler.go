package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/facilitator"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/failpoint"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

const (
	requestLimit  = 1 << 20
	responseLimit = 1 << 20
	upstreamLimit = 20 * time.Second
)

// HeaderSettlementSkipped is a broker hint. It is sent only after this nonce
// has been claimed and the gateway exits before making a settle call.
const HeaderSettlementSkipped = "X-AgentPay-Settlement-Skipped"

// Deps are the gateway's I/O dependencies.
type Deps struct {
	Catalog          catalog.Repository
	Facilitator      facilitator.Facilitator
	NonceClaims      NonceClaims
	Clock            clock.Clock
	GatewayPublicURL string
	UpstreamHTTP     *http.Client
}

// Handler proxies the fixed-price catalog through x402 (D-02, D-05).
type Handler struct {
	catalog  catalog.Repository
	fac      facilitator.Facilitator
	claims   NonceClaims
	clock    clock.Clock
	public   string
	upstream *http.Client
}

// NewHandler panics when required wiring is missing.
func NewHandler(deps Deps) *Handler {
	if deps.Catalog == nil || deps.Facilitator == nil || deps.NonceClaims == nil || deps.Clock == nil || deps.GatewayPublicURL == "" {
		panic("gateway.NewHandler: Catalog, Facilitator, NonceClaims, Clock and GatewayPublicURL are required")
	}
	client := deps.UpstreamHTTP
	if client == nil {
		client = &http.Client{Timeout: upstreamLimit}
	}
	return &Handler{catalog: deps.Catalog, fac: deps.Facilitator, clock: deps.Clock,
		claims: deps.NonceClaims, public: strings.TrimRight(deps.GatewayPublicURL, "/"), upstream: client}
}

// Register mounts the paid resource paths. The wildcard keeps new seeded services
// routable without adding one Gin route for every catalog row.
func (h *Handler) Register(r *gin.Engine) {
	r.Any("/paid/*path", h.serve)
}

func (h *Handler) serve(c *gin.Context) {
	svc, err := h.findService(c.Request.Context(), c.Request.URL.Path)
	if errors.Is(err, catalog.ErrNotFound) {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such paid service"))
		return
	}
	if err != nil {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInternal, "catalog unavailable"))
		return
	}
	if c.Request.Method != svc.Method {
		c.Header("Allow", svc.Method)
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeMethodNotAllowed, "method not allowed on this service"))
		return
	}
	req := h.requirement(svc)
	if c.GetHeader(x402.HeaderPaymentSignature) == "" {
		h.required(c, req, "PAYMENT-SIGNATURE header is required")
		return
	}
	payload, err := x402.DecodePayload(c.GetHeader(x402.HeaderPaymentSignature), svc.Asset)
	if err != nil {
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeInvalidRequest, "invalid PAYMENT-SIGNATURE"))
		return
	}
	if payload.Resource != nil && payload.Resource.URL != h.resource(c).URL {
		h.required(c, req, "payment resource does not match this request")
		return
	}
	if err := x402.Match(req, payload, h.clock.Now()); err != nil {
		h.required(c, req, "payment does not match this service")
		return
	}
	auth := payload.Payload.Authorization
	claimed, err := h.claims.Claim(c.Request.Context(), auth.From, auth.Nonce)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "payment_replay_check_unavailable"})
		return
	}
	if !claimed {
		h.required(c, req, "payment_already_used")
		return
	}
	// A definitive failure lets the buyer release its budget. Keep the nonce
	// claimed so any later delivery cannot settle against the released hold.
	c.Header("Cache-Control", "no-store")
	verified, err := h.fac.Verify(c.Request.Context(), payload, req)
	if err != nil {
		c.Header(HeaderSettlementSkipped, auth.Nonce)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "facilitator_unavailable"})
		return
	}
	if !verified.IsValid || (verified.Payer != "" && !strings.EqualFold(verified.Payer, payload.Payload.Authorization.From)) {
		if verified.InvalidReason != x402.ReasonNonceAlreadyUsed {
			c.Header(HeaderSettlementSkipped, auth.Nonce)
		}
		reason := verified.InvalidReason
		if reason == "" {
			reason = "payment_invalid"
		}
		h.required(c, req, reason)
		return
	}

	body, err := readLimited(c.Request.Body, requestLimit)
	if err != nil {
		c.Header(HeaderSettlementSkipped, auth.Nonce)
		httpapi.Abort(c, httpapi.NewError(httpapi.CodePayloadTooLarge, "request body exceeds 1 MiB"))
		return
	}
	response, err := h.forward(c, svc, body)
	if err != nil {
		c.Header(HeaderSettlementSkipped, auth.Nonce)
		c.JSON(http.StatusBadGateway, gin.H{"error": "upstream_failed"})
		return
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_ = response.Body.Close()
		c.Header(HeaderSettlementSkipped, auth.Nonce)
		c.JSON(http.StatusBadGateway, gin.H{"error": "upstream_failed"})
		return
	}
	// D-14, D-16: retain the durable payer/nonce claim after the resource succeeds, even when
	// settlement returns an unknown result. A retry must reconcile, not call the resource again.

	settled, err := h.fac.Settle(c.Request.Context(), payload, req)
	if err != nil {
		// A timeout or dropped response may follow a successful chain broadcast. Never retry
		// settlement here and never return the upstream body without an explicit success.
		settled = x402.SettlementResponse{ErrorReason: x402.ReasonUnexpectedSettleError,
			Network: req.Network}
		if facilitator.NotSent(err) {
			settled.ErrorReason = "unexpected_settle_error"
		}
		h.settlementFailure(c, settled)
		return
	}
	if !settled.Success {
		h.settlementFailure(c, settled)
		return
	}
	header, err := x402.EncodeSettlement(settled)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "invalid_settlement_response"})
		return
	}
	if _, err := x402.DecodeSettlement(header); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "invalid_settlement_response"})
		return
	}
	failpoint.Inject("gateway.after_settle_before_response")
	c.Header(x402.HeaderPaymentResponse, header)
	c.Header("Cache-Control", "no-store")
	writeResponse(c, response)
}

func (h *Handler) findService(ctx context.Context, requestPath string) (catalog.Service, error) {
	services, err := h.catalog.List(ctx)
	if err != nil {
		return catalog.Service{}, err
	}
	for _, svc := range services {
		if requestPath == strings.TrimRight(svc.GatewayPath, "/") {
			return svc, nil
		}
	}
	return catalog.Service{}, catalog.ErrNotFound
}

func (h *Handler) requirement(svc catalog.Service) x402.PaymentRequirements {
	return x402.PaymentRequirements{
		Scheme: x402.SchemeExact, Network: svc.Network, Amount: svc.Price, Asset: svc.Asset,
		PayTo: svc.PayTo, MaxTimeoutSeconds: int64(svc.MaxTimeoutSeconds),
		Extra: x402.Extra{Name: "USDC", Version: "2"},
	}
}

func (h *Handler) required(c *gin.Context, req x402.PaymentRequirements, reason string) {
	value, err := x402.EncodeRequired(x402.PaymentRequired{
		X402Version: x402.Version, Error: reason, Resource: h.resource(c), Accepts: []x402.PaymentRequirements{req},
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "payment_requirements_invalid"})
		return
	}
	c.Header(x402.HeaderPaymentRequired, value)
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Type", "application/json")
	c.Status(http.StatusPaymentRequired)
	_, _ = io.WriteString(c.Writer, "{}\n")
}

func (h *Handler) resource(c *gin.Context) x402.ResourceInfo {
	return x402.ResourceInfo{
		URL: h.public + c.Request.URL.RequestURI(), Description: "Paid API service", MimeType: "application/json",
	}
}

func (h *Handler) forward(c *gin.Context, svc catalog.Service, body []byte) (*http.Response, error) {
	target, err := url.Parse(svc.UpstreamURL)
	if err != nil {
		return nil, err
	}
	target.RawQuery = c.Request.URL.RawQuery
	ctx, cancel := context.WithTimeout(c.Request.Context(), upstreamLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, svc.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"Accept", "Content-Type", "X-Request-Id"} {
		if value := c.GetHeader(name); value != "" {
			req.Header.Set(name, value)
		}
	}
	resp, err := h.upstream.Do(req)
	if err != nil {
		// Do can return an error after the request was sent, so its outcome is unknown.
		return nil, err
	}
	limited, err := readLimited(resp.Body, responseLimit)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(limited))
	return resp, nil
}

func writeResponse(c *gin.Context, resp *http.Response) {
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		c.Header("Content-Type", contentType)
	}
	c.Status(resp.StatusCode)
	_, _ = io.Copy(c.Writer, resp.Body)
	_ = resp.Body.Close()
}

func readLimited(body io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("body too large")
	}
	return data, nil
}

func (h *Handler) settlementFailure(c *gin.Context, settled x402.SettlementResponse) {
	if settled.Network == "" {
		settled.Network = x402.NetworkBaseSepolia
	}
	header, err := x402.EncodeSettlement(settled)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "settlement_outcome_unknown"})
		return
	}
	if _, err := x402.DecodeSettlement(header); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "settlement_outcome_unknown"})
		return
	}
	c.Header(x402.HeaderPaymentResponse, header)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusPaymentRequired, gin.H{"error": settled.ErrorReason})
}
