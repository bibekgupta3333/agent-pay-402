package purchase

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/signer"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

const (
	processorGatewayBase = "http://agentpayd:8081"
	processorAgentID     = "agent-1"
	processorServiceID   = "service-1"
	processorPayTo       = "0x1111111111111111111111111111111111111111"
	processorAsset       = "0x036cbd53842c5426634e7929541ec2318f3dcf7e"
)

type processorCatalog struct{ service catalog.Service }

func (c processorCatalog) List(context.Context) ([]catalog.Service, error) {
	return []catalog.Service{c.service}, nil
}

func (c processorCatalog) Get(_ context.Context, id string) (catalog.Service, error) {
	if id != c.service.ID {
		return catalog.Service{}, catalog.ErrNotFound
	}
	return c.service, nil
}

type processorSigner struct{ key *ecdsa.PrivateKey }

func (s processorSigner) Address(context.Context, string) (common.Address, error) {
	return crypto.PubkeyToAddress(s.key.PublicKey), nil
}

func (s processorSigner) SignAuthorization(_ context.Context, _ string, req signer.Request) ([]byte, error) {
	digest, err := evm.TypedDataHash(req.Domain, req.Authorization)
	if err != nil {
		return nil, err
	}
	signature, err := crypto.Sign(digest[:], s.key)
	if err != nil {
		return nil, err
	}
	signature[64] += 27
	return signature, nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestX402ProcessorSettlesPaidResponse(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	payer := crypto.PubkeyToAddress(key.PublicKey)
	requirement := processorRequirement()
	challenge := encodeChallenge(t, requirement, "https://gateway.example/paid/market-data?ticker=ETH")
	var calls int
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		if request.URL.String() != processorGatewayBase+"/paid/market-data?ticker=ETH" {
			t.Fatalf("gateway URL = %q", request.URL.String())
		}
		if request.Method != http.MethodGet {
			t.Fatalf("gateway method = %q", request.Method)
		}
		switch calls {
		case 1:
			if request.Header.Get(x402.HeaderPaymentSignature) != "" {
				t.Fatal("unsigned request contained PAYMENT-SIGNATURE")
			}
			return processorResponse(http.StatusPaymentRequired, map[string]string{
				x402.HeaderPaymentRequired: challenge,
			}, ""), nil
		case 2:
			header := request.Header.Get(x402.HeaderPaymentSignature)
			if header == "" {
				t.Fatal("signed request is missing PAYMENT-SIGNATURE")
			}
			payload, decodeErr := x402.DecodePayload(header, processorAsset)
			if decodeErr != nil {
				t.Fatalf("decode payment signature: %v", decodeErr)
			}
			if payload.X402Version != x402.Version || payload.Accepted.Amount != money.Amount(50_000) {
				t.Fatalf("signed payload = %+v", payload)
			}
			verifyTestSignature(t, key, payload)
			settlement, encodeErr := x402.EncodeSettlement(x402.SettlementResponse{
				Success: true, Payer: payer.Hex(), Transaction: "0x" + strings.Repeat("ab", 32),
				Network: x402.NetworkBaseSepolia,
			})
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			return processorResponse(http.StatusOK, map[string]string{
				x402.HeaderPaymentResponse: settlement,
				"Content-Type":             "application/json; charset=utf-8",
			}, `{"ticker":"ETH","close":"3412.18"}`), nil
		default:
			t.Fatalf("unexpected gateway call %d", calls)
			return nil, nil
		}
	})
	processor := newTestX402Processor(t, processorSigner{key}, transport)
	ctx := t.Context()
	payment, request := processorPayment(), processorRequest()
	prepared, err := processor.Prepare(ctx, payment, request)
	if err != nil {
		t.Fatal(err)
	}
	header, err := processor.Sign(ctx, payment, prepared)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := processor.PrepareSubmission(ctx, payment, request, "bad payload"); !errors.Is(err, errPermanentPurchaseStage) {
		t.Fatalf("invalid payload preflight = %v", err)
	}
	send, err := processor.PrepareSubmission(ctx, payment, request, header)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("gateway calls after preflight = %d, want just the unsigned probe", calls)
	}
	outcome, err := send()
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("gateway calls = %d, want exactly 2", calls)
	}
	if outcome.State != StateSettled || outcome.Response == nil || outcome.Response.Status != http.StatusOK {
		t.Fatalf("outcome = %+v", outcome)
	}
	if got := string(outcome.Response.Body); got != `{"ticker":"ETH","close":"3412.18"}` {
		t.Fatalf("upstream body = %s", got)
	}
	if outcome.Payer == nil || *outcome.Payer != payer.Hex() {
		t.Fatalf("payer = %v", outcome.Payer)
	}
	if outcome.TxHash == nil || *outcome.TxHash != "0x"+strings.Repeat("ab", 32) {
		t.Fatalf("transaction hash = %v", outcome.TxHash)
	}
}

func TestX402ProcessorDoesNotRetryUncertainSignedRequest(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	challenge := encodeChallenge(t, processorRequirement(), "https://gateway.example/paid/market-data?ticker=ETH")
	var calls int
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return processorResponse(http.StatusPaymentRequired, map[string]string{
				x402.HeaderPaymentRequired: challenge,
			}, ""), nil
		}
		if request.Header.Get(x402.HeaderPaymentSignature) == "" {
			t.Fatal("second request did not carry its signed payment")
		}
		return nil, errors.New("connection reset after request write")
	})
	processor := newTestX402Processor(t, processorSigner{key}, transport)
	outcome, err := processor.Process(context.Background(), processorPayment(), processorRequest())
	if err == nil || !strings.Contains(err.Error(), "outcome is unknown") {
		t.Fatalf("Process error = %v, want unknown outcome", err)
	}
	if outcome.State != StateUnknown || outcome.Payer == nil || calls != 2 {
		t.Fatalf("outcome = %+v; calls = %d", outcome, calls)
	}
}

func TestSignedPurchaseOutcomeReplaysWithoutResubmission(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	payer := crypto.PubkeyToAddress(key.PublicKey).Hex()
	const resourceURL = processorGatewayBase + "/paid/market-data"
	requirement := processorRequirement()
	challenge := encodeChallenge(t, requirement, resourceURL)
	replayChallenge, err := x402.EncodeRequired(x402.PaymentRequired{
		X402Version: x402.Version, Error: "payment_already_used",
		Resource: x402.ResourceInfo{URL: resourceURL}, Accepts: []x402.PaymentRequirements{requirement},
	})
	if err != nil {
		t.Fatal(err)
	}
	txHash := "0x" + strings.Repeat("ab", 32)
	settlement, err := x402.EncodeSettlement(x402.SettlementResponse{
		Success: true, Transaction: txHash, Payer: payer, Network: requirement.Network,
	})
	if err != nil {
		t.Fatal(err)
	}
	services := processorCatalog{service: catalog.Service{
		ID: serviceID, Method: http.MethodGet, GatewayPath: "/paid/market-data",
		Price: requirement.Amount, Network: requirement.Network, Asset: requirement.Asset,
		PayTo: requirement.PayTo, MaxTimeoutSeconds: int(requirement.MaxTimeoutSeconds),
	}}
	tests := []struct {
		name         string
		status       int
		headers      map[string]string
		cancelOnPaid bool
		transportErr error
		want         State
	}{
		{name: "402 replay challenge", status: http.StatusPaymentRequired, headers: map[string]string{
			x402.HeaderPaymentRequired: replayChallenge,
		}, want: StateUnknown},
		{name: "bare 402", status: http.StatusPaymentRequired, want: StateUnknown},
		{name: "disconnect with unknown settlement", cancelOnPaid: true, transportErr: context.Canceled, want: StateUnknown},
		{name: "disconnect with confirmed settlement", status: http.StatusOK, headers: map[string]string{
			x402.HeaderPaymentResponse: settlement,
		}, cancelOnPaid: true, want: StateSettled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				signature := req.Header.Get(x402.HeaderPaymentSignature)
				if calls == 1 && signature == "" {
					return processorResponse(http.StatusPaymentRequired, map[string]string{
						x402.HeaderPaymentRequired: challenge,
					}, "{}"), nil
				}
				if calls != 2 || signature == "" {
					t.Fatalf("unexpected gateway call %d, signed=%v", calls, signature != "")
				}
				if tc.cancelOnPaid {
					cancel()
				}
				if tc.transportErr != nil {
					return nil, tc.transportErr
				}
				return processorResponse(tc.status, tc.headers, "{}"), nil
			})}
			c := clock.NewFake(time.Unix(1_700_000_000, 0))
			processor, err := NewX402Processor(services, processorSigner{key}, client, c, processorGatewayBase, rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			service := NewService(newFakePurchaseRepo(), services, processor, c, rand.Reader)
			request := Request{ServiceID: serviceID}
			const idempotencyKey = "same-purchase"
			first, _, replayed, err := service.Create(ctx, agentID, idempotencyKey, request)
			if err != nil || replayed || first.State != tc.want {
				t.Fatalf("first purchase state=%s replayed=%v err=%v, want %s", first.State, replayed, err, tc.want)
			}
			replay, _, replayed, err := service.Create(context.Background(), agentID, idempotencyKey, request)
			if err != nil || !replayed || replay.ID != first.ID || replay.State != tc.want || calls != 2 {
				t.Fatalf("replay id=%s state=%s replayed=%v calls=%d err=%v", replay.ID, replay.State, replayed, calls, err)
			}
			if replay.Payer == nil || *replay.Payer != payer {
				t.Fatalf("replay payer=%v, want %s", replay.Payer, payer)
			}
			if tc.want == StateSettled && (replay.TxHash == nil || *replay.TxHash != txHash) {
				t.Fatalf("replay transaction=%v, want %s", replay.TxHash, txHash)
			}
		})
	}
}

func TestX402ProcessorRejectsInvalidChallengeBeforeSigning(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	bad := x402.PaymentRequired{
		X402Version: 1,
		Resource:    x402.ResourceInfo{URL: "https://gateway.example/paid/market-data?ticker=ETH"},
		Accepts:     []x402.PaymentRequirements{processorRequirement()},
	}
	encoded, err := x402.EncodeRequired(bad)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return processorResponse(http.StatusPaymentRequired, map[string]string{
			x402.HeaderPaymentRequired: encoded,
		}, ""), nil
	})
	processor := newTestX402Processor(t, processorSigner{key}, transport)
	if _, err := processor.Process(context.Background(), processorPayment(), processorRequest()); err == nil {
		t.Fatal("invalid x402 version was accepted")
	}
	if calls != 1 {
		t.Fatalf("gateway calls = %d, want one unsigned request", calls)
	}
}

func TestX402ProcessorDoesNotFollowRedirectWithSignature(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	challenge := encodeChallenge(t, processorRequirement(), "https://gateway.example/paid/market-data?ticker=ETH")
	var calls int
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return processorResponse(http.StatusPaymentRequired, map[string]string{
				x402.HeaderPaymentRequired: challenge,
			}, ""), nil
		}
		if request.Header.Get(x402.HeaderPaymentSignature) == "" {
			t.Fatal("redirect scenario did not send signed request")
		}
		return processorResponse(http.StatusTemporaryRedirect, map[string]string{"Location": "/again"}, ""), nil
	})
	processor := newTestX402Processor(t, processorSigner{key}, transport)
	outcome, err := processor.Process(context.Background(), processorPayment(), processorRequest())
	if err == nil || outcome.State != StateUnknown || outcome.Payer == nil || calls != 2 {
		t.Fatalf("outcome = %+v, err = %v, calls = %d", outcome, err, calls)
	}
}

func TestX402ProcessorPreservesTransactionForPendingSettlement(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	challenge := encodeChallenge(t, processorRequirement(), "https://gateway.example/paid/market-data?ticker=ETH")
	transaction := "0x" + strings.Repeat("cd", 32)
	payer := crypto.PubkeyToAddress(key.PublicKey).Hex()
	settlement, err := x402.EncodeSettlement(x402.SettlementResponse{
		Success: false, ErrorReason: "settlement_pending", Payer: payer, Transaction: transaction,
		Network: x402.NetworkBaseSepolia,
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return processorResponse(http.StatusPaymentRequired, map[string]string{
				x402.HeaderPaymentRequired: challenge,
			}, ""), nil
		}
		return processorResponse(http.StatusPaymentRequired, map[string]string{
			x402.HeaderPaymentResponse: settlement,
		}, ""), nil
	})
	processor := newTestX402Processor(t, processorSigner{key}, transport)
	outcome, err := processor.Process(context.Background(), processorPayment(), processorRequest())
	if err == nil || outcome.State != StateUnknown || outcome.Payer == nil || *outcome.Payer != payer ||
		outcome.TxHash == nil || *outcome.TxHash != transaction {
		t.Fatalf("outcome = %+v err=%v", outcome, err)
	}
}

func TestX402ProcessorKeepsSettlementWhenPaidBodyIsTooLarge(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	payer := crypto.PubkeyToAddress(key.PublicKey)
	challenge := encodeChallenge(t, processorRequirement(), "https://gateway.example/paid/market-data?ticker=ETH")
	settlement, err := x402.EncodeSettlement(x402.SettlementResponse{
		Success: true, Payer: payer.Hex(), Transaction: "0x" + strings.Repeat("ef", 32),
		Network: x402.NetworkBaseSepolia,
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return processorResponse(http.StatusPaymentRequired, map[string]string{
				x402.HeaderPaymentRequired: challenge,
			}, ""), nil
		}
		return processorResponse(http.StatusOK, map[string]string{
			x402.HeaderPaymentResponse: settlement,
			"Content-Type":             "application/json",
		}, strings.Repeat("x", maxGatewayResponseBytes+1)), nil
	})
	processor := newTestX402Processor(t, processorSigner{key}, transport)
	outcome, err := processor.Process(context.Background(), processorPayment(), processorRequest())
	if err != nil || outcome.State != StateSettled || outcome.Response == nil || len(outcome.Response.Body) != 0 ||
		outcome.Payer == nil || *outcome.Payer != payer.Hex() || outcome.TxHash == nil {
		t.Fatalf("outcome = %+v err=%v", outcome, err)
	}
}

func newTestX402Processor(t *testing.T, paymentSigner signer.Signer, transport http.RoundTripper) *X402Processor {
	t.Helper()
	service := catalog.Service{
		ID: processorServiceID, Method: http.MethodGet, GatewayPath: "/paid/market-data",
		Price: 50_000, Network: x402.NetworkBaseSepolia,
		Asset: processorAsset, PayTo: processorPayTo, MaxTimeoutSeconds: 30,
	}
	processor, err := NewX402Processor(
		processorCatalog{service: service}, paymentSigner,
		&http.Client{Transport: transport}, clock.NewFake(time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)),
		processorGatewayBase, bytes.NewReader(bytes.Repeat([]byte{0x01}, 32)),
	)
	if err != nil {
		t.Fatal(err)
	}
	return processor
}

func processorPayment() Payment {
	return Payment{
		ID: "purchase-1", AgentID: processorAgentID, ServiceID: processorServiceID,
		Amount: 50_000, Network: x402.NetworkBaseSepolia, Asset: processorAsset, PayTo: processorPayTo,
	}
}

func processorRequest() json.RawMessage {
	return json.RawMessage(`{"service_id":"service-1","request":{"method":"GET","path":"/","query":{"ticker":"ETH"},"body":null}}`)
}

func processorRequirement() x402.PaymentRequirements {
	return x402.PaymentRequirements{
		Scheme: "exact", Network: x402.NetworkBaseSepolia, Amount: 50_000,
		Asset: processorAsset, PayTo: processorPayTo, MaxTimeoutSeconds: 30,
		Extra: x402.Extra{Name: "USDC", Version: "2"},
	}
}

func encodeChallenge(t *testing.T, requirement x402.PaymentRequirements, resourceURL string) string {
	t.Helper()
	value, err := x402.EncodeRequired(x402.PaymentRequired{
		X402Version: x402.Version,
		Resource:    x402.ResourceInfo{URL: resourceURL},
		Accepts:     []x402.PaymentRequirements{requirement},
	})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func processorResponse(status int, headers map[string]string, body string) *http.Response {
	responseHeaders := make(http.Header, len(headers))
	for name, value := range headers {
		responseHeaders.Set(name, value)
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     responseHeaders,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func verifyTestSignature(t *testing.T, key *ecdsa.PrivateKey, payload x402.PaymentPayload) {
	t.Helper()
	authorization := payload.Payload.Authorization
	var nonce [32]byte
	decodedNonce, err := hex.DecodeString(strings.TrimPrefix(authorization.Nonce, "0x"))
	if err != nil || len(decodedNonce) != len(nonce) {
		t.Fatalf("decode nonce %q: %v", authorization.Nonce, err)
	}
	copy(nonce[:], decodedNonce)
	from := common.HexToAddress(authorization.From)
	to := common.HexToAddress(authorization.To)
	value := money.Amount(authorization.Value)
	validAfter := time.Unix(int64(authorization.ValidAfter), 0)
	validBefore := time.Unix(int64(authorization.ValidBefore), 0)
	auth, err := evm.BuildAuthorization(from, to, value, validAfter, validBefore, nonce)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := evm.TypedDataHash(evm.BaseSepoliaUSDCDomain(), auth)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := hex.DecodeString(strings.TrimPrefix(payload.Payload.Signature, "0x"))
	if err != nil || len(signature) != 65 {
		t.Fatalf("decode signature: %v", err)
	}
	signature[64] -= 27
	recovered, err := crypto.SigToPub(digest[:], signature)
	if err != nil {
		t.Fatalf("recover signer: %v", err)
	}
	if got := crypto.PubkeyToAddress(*recovered); got != crypto.PubkeyToAddress(key.PublicKey) {
		t.Fatalf("recovered signer = %s", got.Hex())
	}
}

func TestX402ProcessorClassifiesUnexpectedChallengeStatus(t *testing.T) {
	for _, tc := range []struct {
		status    int
		permanent bool
	}{
		{http.StatusRequestTimeout, false},
		{http.StatusTooEarly, false},
		{http.StatusTooManyRequests, false},
		{http.StatusServiceUnavailable, false},
		{http.StatusBadRequest, true},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return processorResponse(tc.status, nil, ""), nil
			})
			processor := newTestX402Processor(t, processorSigner{}, transport)
			_, err := processor.Prepare(t.Context(), processorPayment(), processorRequest())
			if err == nil || errors.Is(err, errPermanentPurchaseStage) != tc.permanent {
				t.Fatalf("prepare returned %v, want permanent=%t", err, tc.permanent)
			}
		})
	}
}
