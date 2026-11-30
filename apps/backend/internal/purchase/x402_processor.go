package purchase

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/gateway"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/signer"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

const (
	maxGatewayResponseBytes = 1 << 20
	maxAuthorizationWindow  = 5 * time.Minute
	defaultBuyerWindow      = 120 * time.Second
	clockSkewAllowance      = time.Second
)

// X402Processor pays one catalog service through the internal gateway. It only signs the
// Base Sepolia USDC authorization; settlement is performed by the gateway's configured facilitator.
type X402Processor struct {
	catalog        catalog.Repository
	signer         signer.Signer
	client         *http.Client
	clock          clock.Clock
	gatewayBaseURL *url.URL
	rand           io.Reader
}

// NewX402Processor constructs the sandbox-safe gateway client. Redirects are returned to the
// caller as responses so a PAYMENT-SIGNATURE can never be replayed by automatic redirect handling.
func NewX402Processor(
	services catalog.Repository,
	paymentSigner signer.Signer,
	client *http.Client,
	c clock.Clock,
	gatewayBaseURL string,
	rnd io.Reader,
) (*X402Processor, error) {
	if services == nil || paymentSigner == nil || client == nil || c == nil || rnd == nil {
		return nil, errors.New("purchase.NewX402Processor: nil dependency")
	}
	base, err := url.Parse(strings.TrimSpace(gatewayBaseURL))
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("purchase.NewX402Processor: invalid gateway base URL")
	}
	clientCopy := *client
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &X402Processor{
		catalog: services, signer: paymentSigner, client: &clientCopy, clock: c,
		gatewayBaseURL: base, rand: rnd,
	}, nil
}

// errPermanentPurchaseStage identifies a failure that retrying the same
// purchase cannot fix. Unclassified dependency errors remain recoverable.
var errPermanentPurchaseStage = errors.New("permanent purchase stage failure")

func permanentPurchaseError(err error) error {
	return fmt.Errorf("%w: %w", errPermanentPurchaseStage, err)
}

func classifySignerError(err error) error {
	switch {
	case errors.Is(err, signer.ErrKeyNotFound), errors.Is(err, signer.ErrWrongPayer),
		errors.Is(err, signer.ErrNotAllowlisted), errors.Is(err, signer.ErrEmptyAgentID),
		errors.Is(err, evm.ErrInvalidAuthorization):
		return permanentPurchaseError(err)
	default:
		return err
	}
}

type purchaseCall struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query"`
	Body   json.RawMessage   `json:"body"`
}

// PreparedAuthorization carries the exact terms and unsigned authorization that must
// be persisted before signing (D-14, D-16).
type PreparedAuthorization struct {
	Required      x402.PaymentRequired
	Requirement   x402.PaymentRequirements
	Authorization evm.Authorization
}

// Process runs the staged gateway client for the legacy M1 purchase path.
func (p *X402Processor) Process(ctx context.Context, payment Payment, request json.RawMessage) (Outcome, error) {
	prepared, err := p.Prepare(ctx, payment, request)
	if err != nil {
		return Outcome{}, err
	}
	header, err := p.Sign(ctx, payment, prepared)
	if err != nil {
		return Outcome{}, fmt.Errorf("sign gateway payment authorization: %w", err)
	}
	send, err := p.PrepareSubmission(ctx, payment, request, header)
	if err != nil {
		return Outcome{}, err
	}
	return send()
}

func (p *X402Processor) gatewayCall(ctx context.Context, payment Payment, request json.RawMessage) (catalog.Service, purchaseCall, *url.URL, error) {
	service, err := p.catalog.Get(ctx, payment.ServiceID)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			err = permanentPurchaseError(err)
		}
		return catalog.Service{}, purchaseCall{}, nil, fmt.Errorf("load purchase service: %w", err)
	}
	if err := matchCatalogPayment(service, payment); err != nil {
		return catalog.Service{}, purchaseCall{}, nil, permanentPurchaseError(err)
	}
	call, err := decodePurchaseCall(request, service.Method)
	if err != nil {
		return catalog.Service{}, purchaseCall{}, nil, permanentPurchaseError(err)
	}
	endpoint, err := p.endpoint(service.GatewayPath, call.Path, call.Query)
	if err != nil {
		return catalog.Service{}, purchaseCall{}, nil, permanentPurchaseError(err)
	}
	return service, call, endpoint, nil
}

// Prepare probes the gateway and allocates a nonce without signing or sending it.
func (p *X402Processor) Prepare(ctx context.Context, payment Payment, request json.RawMessage) (PreparedAuthorization, error) {
	service, call, endpoint, err := p.gatewayCall(ctx, payment, request)
	if err != nil {
		return PreparedAuthorization{}, err
	}
	unsigned, err := p.newGatewayRequest(ctx, call, endpoint)
	if err != nil {
		return PreparedAuthorization{}, permanentPurchaseError(err)
	}
	challenge, err := p.client.Do(unsigned)
	if err != nil {
		return PreparedAuthorization{}, fmt.Errorf("request gateway payment challenge: %w", err)
	}
	defer func() { _ = challenge.Body.Close() }()
	if challenge.StatusCode != http.StatusPaymentRequired {
		err := fmt.Errorf("gateway returned %s without a payment challenge", challenge.Status)
		switch challenge.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
			return PreparedAuthorization{}, err
		}
		if challenge.StatusCode >= http.StatusInternalServerError {
			return PreparedAuthorization{}, err
		}
		return PreparedAuthorization{}, permanentPurchaseError(err)
	}
	requiredHeader := challenge.Header.Get(x402.HeaderPaymentRequired)
	if requiredHeader == "" {
		return PreparedAuthorization{}, permanentPurchaseError(errors.New("gateway 402 response is missing PAYMENT-REQUIRED"))
	}
	required, err := x402.DecodeRequired(requiredHeader, service.Asset)
	if err != nil {
		return PreparedAuthorization{}, permanentPurchaseError(fmt.Errorf("decode gateway payment requirements: %w", err))
	}
	resourceURL, resourceErr := url.Parse(required.Resource.URL)
	if resourceErr != nil || resourceURL.Host == "" || resourceURL.User != nil ||
		(resourceURL.Scheme != "http" && resourceURL.Scheme != "https") || resourceURL.Fragment != "" ||
		resourceURL.Path != endpoint.Path || resourceURL.RawQuery != endpoint.RawQuery {
		return PreparedAuthorization{}, permanentPurchaseError(errors.New("gateway payment resource does not match requested endpoint"))
	}
	requirement, ok := matchingRequirement(required.Accepts, payment)
	if !ok {
		return PreparedAuthorization{}, permanentPurchaseError(errors.New("gateway payment requirements do not match the catalog purchase"))
	}
	authorization, err := p.prepareAuthorization(ctx, payment, requirement)
	if err != nil {
		return PreparedAuthorization{}, err
	}
	return PreparedAuthorization{Required: required, Requirement: requirement, Authorization: authorization}, nil
}

// PrepareSubmission resolves the endpoint and validates and builds the signed request.
// It performs no paid HTTP call. Invoke the returned function once, after SUBMITTED commits.
func (p *X402Processor) PrepareSubmission(ctx context.Context, payment Payment, request json.RawMessage, signature string) (func() (Outcome, error), error) {
	service, call, endpoint, err := p.gatewayCall(ctx, payment, request)
	if err != nil {
		return nil, err
	}
	payload, err := x402.DecodePayload(signature, service.Asset)
	if err != nil {
		return nil, permanentPurchaseError(fmt.Errorf("decode stored payment authorization: %w", err))
	}
	if _, ok := matchingRequirement([]x402.PaymentRequirements{payload.Accepted}, payment); !ok {
		return nil, permanentPurchaseError(errors.New("stored authorization does not match the catalog purchase"))
	}
	payer := common.HexToAddress(payload.Payload.Authorization.From)
	nonce := payload.Payload.Authorization.Nonce
	signed, err := p.newGatewayRequest(ctx, call, endpoint)
	if err != nil {
		return nil, permanentPurchaseError(err)
	}
	signed.Header.Set(x402.HeaderPaymentSignature, signature)
	return func() (Outcome, error) {
		return p.sendSigned(signed, payment, payer, nonce)
	}, nil
}

func (p *X402Processor) sendSigned(signed *http.Request, payment Payment, payer common.Address, nonce string) (Outcome, error) {
	response, err := p.client.Do(signed)
	if err != nil {
		payerString := payer.Hex()
		return Outcome{State: StateUnknown, Payer: &payerString}, fmt.Errorf("signed gateway request outcome is unknown: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	payerString := payer.Hex()
	unknown := func(err error, transaction string) (Outcome, error) {
		outcome := Outcome{State: StateUnknown, Payer: &payerString}
		if transaction != "" {
			txHash := strings.ToLower(transaction)
			outcome.TxHash = &txHash
		}
		return outcome, err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		settlementHeader := response.Header.Get(x402.HeaderPaymentResponse)
		if settlementHeader == "" && nonce != "" && response.Header.Get(gateway.HeaderSettlementSkipped) == nonce {
			switch response.StatusCode {
			case http.StatusPaymentRequired, http.StatusRequestEntityTooLarge, http.StatusBadGateway, http.StatusServiceUnavailable:
				return Outcome{State: StateFailed, Payer: &payerString}, nil
			}
		}
		// A bare 402 could be a replay rejection after an earlier delivery of this authorization.
		var transaction string
		if settlementHeader != "" {
			if settlement, decodeErr := x402.DecodeSettlement(settlementHeader); decodeErr == nil {
				transaction = settlement.Transaction
			}
		}
		return unknown(fmt.Errorf("signed gateway request returned %s", response.Status), transaction)
	}
	settlementHeader := response.Header.Get(x402.HeaderPaymentResponse)
	if settlementHeader == "" {
		return unknown(errors.New("signed gateway response is missing PAYMENT-RESPONSE"), "")
	}
	settlement, err := x402.DecodeSettlement(settlementHeader)
	if err != nil {
		return unknown(fmt.Errorf("decode gateway payment response: %w", err), "")
	}
	if !settlement.Success {
		return unknown(fmt.Errorf("gateway did not confirm payment settlement: %s", settlement.ErrorReason), settlement.Transaction)
	}
	if settlement.Amount != nil && *settlement.Amount != payment.Amount {
		return unknown(errors.New("gateway payment response amount does not match purchase"), settlement.Transaction)
	}
	if settlement.Payer != "" {
		if !common.IsHexAddress(settlement.Payer) || common.HexToAddress(settlement.Payer) != payer {
			return unknown(errors.New("gateway payment response payer does not match signer"), settlement.Transaction)
		}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxGatewayResponseBytes+1))
	if err != nil {
		body = nil
	}
	if len(body) > maxGatewayResponseBytes {
		body = nil
	}
	if len(body) > 0 && !json.Valid(body) {
		body, err = json.Marshal(string(body))
		if err != nil {
			return Outcome{State: StatePending}, fmt.Errorf("encode paid gateway response: %w", err)
		}
	}
	responseHeaders := make(map[string]string, 1)
	if contentType := response.Header.Get("Content-Type"); contentType != "" {
		responseHeaders["content-type"] = contentType
	}
	result := &UpstreamResponse{Status: response.StatusCode, Headers: responseHeaders, Body: body}
	txHash := strings.ToLower(settlement.Transaction)
	return Outcome{
		State: StateSettled, Response: result, Payer: &payerString, TxHash: &txHash,
	}, nil
}

func matchCatalogPayment(service catalog.Service, payment Payment) error {
	if service.ID != payment.ServiceID || service.Price != payment.Amount ||
		!strings.EqualFold(service.Network, payment.Network) || !strings.EqualFold(service.Asset, payment.Asset) ||
		!strings.EqualFold(service.PayTo, payment.PayTo) {
		return errors.New("purchase payment no longer matches the catalog service")
	}
	if !strings.EqualFold(payment.Network, x402.NetworkBaseSepolia) || !strings.EqualFold(payment.Asset, x402.USDCBaseSepolia) {
		return errors.New("purchase processor supports only Base Sepolia USDC")
	}
	return nil
}

func decodePurchaseCall(raw json.RawMessage, serviceMethod string) (purchaseCall, error) {
	var envelope struct {
		Request json.RawMessage `json:"request"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return purchaseCall{}, fmt.Errorf("decode canonical purchase request: %w", err)
	}
	call := purchaseCall{Method: serviceMethod, Path: "/"}
	if len(envelope.Request) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Request), []byte("null")) {
		return call, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(envelope.Request))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&call); err != nil {
		return purchaseCall{}, fmt.Errorf("decode paid API request: %w", err)
	}
	if call.Method == "" {
		call.Method = serviceMethod
	}
	call.Method = strings.ToUpper(call.Method)
	if call.Method != serviceMethod || (call.Method != http.MethodGet && call.Method != http.MethodPost) {
		return purchaseCall{}, errors.New("purchase request method does not match catalog service")
	}
	if call.Path == "" {
		call.Path = "/"
	}
	if err := safeSuffix(call.Path); err != nil {
		return purchaseCall{}, err
	}
	if call.Body != nil && !json.Valid(call.Body) {
		return purchaseCall{}, errors.New("purchase request body must be valid JSON")
	}
	return call, nil
}

func safeSuffix(value string) error {
	if !strings.HasPrefix(value, "/") || strings.ContainsAny(value, "?#\\") {
		return errors.New("purchase request path must be an absolute path without query or fragment")
	}
	for _, segment := range strings.Split(value, "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\") {
			return errors.New("purchase request path contains an invalid segment")
		}
	}
	return nil
}

func (p *X402Processor) endpoint(gatewayPath, suffix string, query map[string]string) (*url.URL, error) {
	if err := safeSuffix(gatewayPath); err != nil {
		return nil, fmt.Errorf("invalid catalog gateway path: %w", err)
	}
	joined := path.Join(gatewayPath, suffix)
	endpoint := *p.gatewayBaseURL
	basePath := strings.TrimRight(endpoint.Path, "/")
	endpoint.Path = path.Join(basePath, joined)
	values := make(url.Values, len(query))
	for key, value := range query {
		if key == "" {
			return nil, errors.New("purchase request query has an empty key")
		}
		values.Set(key, value)
	}
	endpoint.RawQuery = values.Encode()
	return &endpoint, nil
}

func (p *X402Processor) newGatewayRequest(ctx context.Context, call purchaseCall, endpoint *url.URL) (*http.Request, error) {
	var body io.Reader
	if len(call.Body) > 0 && !bytes.Equal(bytes.TrimSpace(call.Body), []byte("null")) {
		body = bytes.NewReader(call.Body)
	}
	request, err := http.NewRequestWithContext(ctx, call.Method, endpoint.String(), body)
	if err != nil {
		return nil, fmt.Errorf("build gateway request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return request, nil
}

func matchingRequirement(requirements []x402.PaymentRequirements, payment Payment) (x402.PaymentRequirements, bool) {
	for _, requirement := range requirements {
		if requirement.Amount == payment.Amount && strings.EqualFold(requirement.Network, payment.Network) &&
			strings.EqualFold(requirement.Asset, payment.Asset) && strings.EqualFold(requirement.PayTo, payment.PayTo) {
			return requirement, true
		}
	}
	return x402.PaymentRequirements{}, false
}

func (p *X402Processor) prepareAuthorization(
	ctx context.Context,
	payment Payment,
	requirement x402.PaymentRequirements,
) (evm.Authorization, error) {
	domain := evm.BaseSepoliaUSDCDomain()
	if requirement.Extra.Name != domain.Name || requirement.Extra.Version != domain.Version {
		return evm.Authorization{}, permanentPurchaseError(errors.New("gateway offered an unsupported USDC signing domain"))
	}
	from, err := p.signer.Address(ctx, payment.AgentID)
	if err != nil {
		return evm.Authorization{}, fmt.Errorf("get agent signer address: %w", classifySignerError(err))
	}
	nonce, err := evm.NewNonce(p.rand)
	if err != nil {
		return evm.Authorization{}, err
	}
	now := p.clock.Now().UTC()
	if requirement.MaxTimeoutSeconds <= 0 || requirement.MaxTimeoutSeconds > int64(maxAuthorizationWindow/time.Second) {
		return evm.Authorization{}, permanentPurchaseError(errors.New("gateway authorization timeout is outside the 5 minute sandbox limit"))
	}
	window := min(defaultBuyerWindow, time.Duration(requirement.MaxTimeoutSeconds)*time.Second)
	authorization, err := evm.BuildAuthorization(
		from, common.HexToAddress(requirement.PayTo), requirement.Amount,
		now.Add(-clockSkewAllowance), now.Add(window), nonce,
	)
	if err != nil {
		return evm.Authorization{}, permanentPurchaseError(fmt.Errorf("build EIP-3009 authorization: %w", err))
	}
	return authorization, nil
}

// Sign signs the prepared authorization without generating a new nonce or sending a request.
func (p *X402Processor) Sign(ctx context.Context, payment Payment, prepared PreparedAuthorization) (string, error) {
	requirement := prepared.Requirement
	required := prepared.Required
	authorization := prepared.Authorization
	domain := evm.BaseSepoliaUSDCDomain()
	from := authorization.From
	asset := common.HexToAddress(requirement.Asset)
	if asset != domain.VerifyingContract {
		return "", permanentPurchaseError(errors.New("gateway asset does not match Base Sepolia USDC"))
	}
	sig, err := p.signer.SignAuthorization(ctx, payment.AgentID, signer.Request{
		Network: requirement.Network, Asset: asset, Domain: domain, Authorization: authorization,
	})
	if err != nil {
		return "", classifySignerError(err)
	}
	if len(sig) != 65 || (sig[64] != 27 && sig[64] != 28) {
		return "", permanentPurchaseError(errors.New("signer returned an invalid 65 byte EIP-712 signature"))
	}
	resource := required.Resource
	header, err := x402.EncodePayload(x402.PaymentPayload{
		X402Version: x402.Version,
		Resource:    &resource,
		Extensions:  required.Extensions,
		Accepted:    requirement,
		Payload: x402.ExactPayload{
			Signature: "0x" + hex.EncodeToString(sig),
			Authorization: x402.Authorization{
				From: from.Hex(), To: authorization.To.Hex(), Value: payment.Amount,
				ValidAfter: x402.Timestamp(authorization.ValidAfter), ValidBefore: x402.Timestamp(authorization.ValidBefore),
				Nonce: "0x" + hex.EncodeToString(authorization.Nonce[:]),
			},
		},
	})
	if err != nil {
		return "", permanentPurchaseError(err)
	}
	return header, nil
}

var _ Processor = (*X402Processor)(nil)
