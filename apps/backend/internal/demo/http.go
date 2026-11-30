package demo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
)

// Register mounts the demo endpoints on the admin-authenticated group when
// DEMO_MODE is enabled. A disabled service registers no routes.
func (s *Service) Register(admin *gin.RouterGroup) {
	if s == nil {
		return
	}
	admin.POST("/demo/reset", func(c *gin.Context) {
		result, err := s.Reset(c.Request.Context())
		write(c, result, err)
	})
	admin.POST("/demo/scenarios/:name", func(c *gin.Context) {
		result, err := s.Run(c.Request.Context(), c.Param("name"))
		write(c, result, err)
	})
}

func write(c *gin.Context, result any, err error) {
	switch {
	case errors.Is(err, ErrInProgress):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeDemoInProgress, "another demo operation is in progress"))
	case errors.Is(err, ErrScenario):
		httpapi.Abort(c, httpapi.NewError(httpapi.CodeNotFound, "no such demo scenario"))
	case err != nil:
		httpapi.Abort(c, httpapi.Internal(err))
	default:
		c.JSON(http.StatusOK, result)
	}
}

// PurchaseResult contains the safe response metadata needed by the scenario checks.
type PurchaseResult struct {
	Status    int
	PaymentID string
	State     purchase.State
	TxHash    *string
	Code      httpapi.Code
	Reason    string
	Replayed  bool
	Digest    [sha256.Size]byte
}

func (r PurchaseResult) settled() bool {
	return r.Status == http.StatusOK && r.State == purchase.StateSettled && r.PaymentID != ""
}

type HTTPBuyer struct {
	endpoint string
	client   http.Client
}

// NewHTTPBuyer targets the sandbox's own API origin. It refuses redirects so the
// dedicated agent credential stays on that origin.
func NewHTTPBuyer(baseURL string, client *http.Client) (*HTTPBuyer, error) {
	base, err := apiOrigin(baseURL)
	if err != nil {
		return nil, err
	}
	bounded, err := noRedirectClient(client)
	if err != nil {
		return nil, err
	}
	base.Path = "/v1/purchases"
	return &HTTPBuyer{endpoint: base.String(), client: bounded}, nil
}

// Purchase sends an ordinary, authenticated agent purchase. Only safe metadata
// and a response digest leave the buyer.
func (b *HTTPBuyer) Purchase(ctx context.Context, key agent.APIKey, idempotencyKey, serviceID string) (PurchaseResult, error) {
	body, err := json.Marshal(purchase.Request{ServiceID: serviceID, Request: json.RawMessage("{}")})
	if err != nil {
		return PurchaseResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, bytes.NewReader(body))
	if err != nil {
		return PurchaseResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key.Reveal())
	req.Header.Set("Idempotency-Key", idempotencyKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return PurchaseResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	const maxResponse = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return PurchaseResult{}, err
	}
	if len(data) > maxResponse {
		return PurchaseResult{}, errors.New("demo: purchase response exceeds limit")
	}
	result := PurchaseResult{
		Status: resp.StatusCode, Replayed: resp.Header.Get("Idempotent-Replayed") == "true", Digest: sha256.Sum256(data),
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var envelope purchase.Envelope
		if err := json.Unmarshal(data, &envelope); err != nil {
			return PurchaseResult{}, err
		}
		result.PaymentID, result.State, result.TxHash = envelope.Payment.ID, envelope.Payment.State, envelope.Payment.TxHash
	} else {
		var problem httpapi.Problem
		if err := json.Unmarshal(data, &problem); err != nil {
			return PurchaseResult{}, err
		}
		result.Code, result.Reason, result.PaymentID = problem.Code, problem.Reason, problem.PaymentID
	}
	return result, nil
}

func noRedirectClient(client *http.Client) (http.Client, error) {
	if client == nil || client.Timeout <= 0 {
		return http.Client{}, errors.New("demo: HTTP client with a timeout required")
	}
	bounded := *client
	bounded.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return bounded, nil
}

func apiOrigin(baseURL string) (*url.URL, error) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "http" && base.Scheme != "https") ||
		(base.Path != "" && base.Path != "/") || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("demo: expected an HTTP(S) API origin")
	}
	return base, nil
}
