package mockfac

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// MaxBodyBytes caps a request body, like the 64 KiB header cap of x402-protocol.md §10.
const MaxBodyBytes = 64 << 10

// Bound the stall when a scenario caller sends a request without a deadline.
const maxSettleStall = 2 * time.Minute

// Deps are the router's dependencies. Log, Clock, Ready and Facilitator are required.
type Deps struct {
	Log         *slog.Logger
	Clock       httpapi.Clock // request-log latency (D-32)
	Ready       httpapi.ReadyChecker
	Facilitator *Facilitator
	// Scenarios binds POST /_scenario. Off by default: the switch can break every payment, so only test
	// stacks (compose, MOCKFAC_SCENARIOS=true) expose it; elsewhere the route does not exist (404).
	Scenarios bool
}

// NewRouter builds the mock's Gin engine. Like the demo merchant it stands in for a third party, so it
// reuses only httpapi's request-ID, slog logging and recovery middleware, and answers in the facilitator's
// own JSON shapes (x402-protocol.md §5). It panics on missing deps (wiring bug).
func NewRouter(deps Deps) *gin.Engine {
	if deps.Log == nil || deps.Clock == nil || deps.Ready == nil || deps.Facilitator == nil {
		panic("mockfac.NewRouter: Log, Clock, Ready and Facilitator are required")
	}
	r := gin.New()
	r.Use(httpapi.RequestID(), httpapi.RequestLogger(deps.Log, deps.Clock), httpapi.Recovery(deps.Log))
	r.NoRoute(func(c *gin.Context) { c.JSON(http.StatusNotFound, gin.H{"error": "not_found"}) })

	h := &handler{fac: deps.Facilitator, ready: deps.Ready}
	r.GET("/livez", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/readyz", h.readyz)
	r.GET("/supported", func(c *gin.Context) { c.JSON(http.StatusOK, Supported()) })
	r.POST("/verify", h.verify)
	r.POST("/settle", h.settle)
	r.POST("/rpc", h.rpc)
	if deps.Scenarios {
		r.POST("/_scenario", h.setScenario)
	}
	return r
}

type handler struct {
	fac   *Facilitator
	ready httpapi.ReadyChecker
}

// readyz is 503 once shutdown starts, so compose and Kubernetes stop routing to us.
func (h *handler) readyz(c *gin.Context) {
	if !h.ready.Ready() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "draining"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// verify answers 400 for a body that is not JSON (like x402.org's missing_parameters) and 200 with
// isValid true or false otherwise.
func (h *handler) verify(c *gin.Context) {
	req, err := decodeRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, VerifyResponse{InvalidReason: ReasonInvalidPayload, InvalidMessage: err.Error()})
		return
	}
	if h.fac.takeScenario(ScenarioVerify5xx) == ScenarioVerify5xx {
		c.JSON(http.StatusInternalServerError, VerifyResponse{InvalidReason: "unexpected_verify_error"})
		return
	}
	c.JSON(http.StatusOK, h.fac.Verify(req))
}

// settle answers 400 for a body that is not JSON and 200 with success true or false otherwise; the body is
// a SettlementResponse either way, with transaction "" when nothing was recorded.
func (h *handler) settle(c *gin.Context) {
	req, err := decodeRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, x402.SettlementResponse{
			ErrorReason: ReasonInvalidPayload, ErrorMessage: err.Error(), Network: x402.NetworkBaseSepolia,
		})
		return
	}
	fault := h.fac.takeScenario(ScenarioSettle5xx, ScenarioSettleTimeout, ScenarioSettleLostResponse)
	switch fault {
	case ScenarioSettle5xx:
		c.JSON(http.StatusInternalServerError, x402.SettlementResponse{
			ErrorReason: x402.ReasonUnexpectedSettleError, Network: x402.NetworkBaseSepolia,
		})
		return
	case ScenarioSettleTimeout:
		ctx, cancel := context.WithTimeout(c.Request.Context(), maxSettleStall)
		defer cancel()
		<-ctx.Done()
		// The fake chain write outlives the client's deadline, like a late settlement.
		h.fac.Settle(req)
		panic(http.ErrAbortHandler)
	}
	settled := h.fac.Settle(req)
	if settled.Success && (h.fac.takePayerLoss(common.HexToAddress(settled.Payer)) || fault == ScenarioSettleLostResponse) {
		// net/http aborts the response without sending headers. The fake chain write is already visible.
		panic(http.ErrAbortHandler)
	}
	c.JSON(http.StatusOK, settled)
}

// decodeRequest reads a /verify or /settle body.
func decodeRequest(c *gin.Context) (Request, error) {
	var req Request
	if err := decodeJSON(c, &req, false); err != nil {
		return Request{}, err
	}
	return req, nil
}

// decodeJSON reads the request body, bounded by MaxBodyBytes, as exactly one JSON value into v through
// x402.DecodeJSON, the same strict path the facilitator client uses (no repeated or case-variant keys, no
// trailing data). strict also refuses unknown keys.
func decodeJSON(c *gin.Context, v any, strict bool) error {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, MaxBodyBytes))
	if err != nil {
		return err
	}
	if err := x402.DecodeJSON(raw, v); err != nil {
		return err
	}
	if strict {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			return err
		}
	}
	return nil
}
