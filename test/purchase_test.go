//go:build integration

package test_test

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const purchasesPath = "/v1/purchases"

type purchaseEnvelope struct {
	Payment struct {
		ID        string `json:"id"`
		State     string `json:"state"`
		ServiceID string `json:"service_id"`
		Amount    string `json:"amount"`
		Network   string `json:"network"`
		Payer     string `json:"payer"`
		TxHash    string `json:"tx_hash"`
	} `json:"payment"`
	Response *struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		Body    struct {
			Ticker string `json:"ticker"`
			Close  string `json:"close"`
		} `json:"body"`
	} `json:"response"`
}

// TestMinimalPurchaseMock uses the live API, gateway, merchant, and mock facilitator.
// From the repo root, run FACILITATOR=mock make up, then
// AGENTPAY_BASE_URL=http://localhost:18080 go test -tags integration -count=1 ./test -run '^TestMinimalPurchaseMock$'.
// The test creates two agents in the local database. Use a disposable stack.
func TestMinimalPurchaseMock(t *testing.T) {
	baseURL := strings.TrimRight(os.Getenv("AGENTPAY_BASE_URL"), "/")
	if baseURL == "" {
		t.Skip("set AGENTPAY_BASE_URL to the running mock stack's API to run the purchase smoke test")
	}
	adminToken := os.Getenv("AGENTPAY_ADMIN_TOKEN")
	if adminToken == "" {
		adminToken = "dev-admin-token"
	}
	api := purchaseAPI{
		baseURL: baseURL,
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	t.Cleanup(api.client.CloseIdleConnections)

	owner := api.createAgent(t, adminToken, "Purchase smoke buyer")
	other := api.createAgent(t, adminToken, "Purchase smoke reader")
	api.request(t, http.MethodPost, "/v1/admin/agents/"+owner.Agent.ID+"/fund", adminToken, "purchase-smoke-fund",
		`{"amount":"1000000"}`, http.StatusOK, nil)
	var catalog struct {
		Data []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Price string `json:"price"`
		} `json:"data"`
	}
	api.request(t, http.MethodGet, "/v1/services", owner.APIKey, "", "", http.StatusOK, &catalog)
	var serviceID string
	for _, service := range catalog.Data {
		if service.Name == "Market data API" {
			if service.Price != "50000" {
				t.Fatalf("market data price = %q, want 50000 atomic USDC units", service.Price)
			}
			serviceID = service.ID
			break
		}
	}
	if serviceID == "" {
		t.Fatal("market data service missing from catalog")
	}

	body := func(query string) string {
		return fmt.Sprintf(`{"service_id":%q,"request":{"method":"GET","path":"/","query":%s},"max_amount":"50000"}`, serviceID, query)
	}
	t.Run("settled", func(t *testing.T) {
		const key = "market-data-settled"
		order := body(`{"ticker":"ETH"}`)
		var bought purchaseEnvelope
		api.request(t, http.MethodPost, purchasesPath, owner.APIKey, key, order, http.StatusOK, &bought)

		payment := bought.Payment
		txHash, err := hex.DecodeString(strings.TrimPrefix(payment.TxHash, "0x"))
		if payment.ID == "" || payment.ServiceID != serviceID || payment.State != "SETTLED" ||
			payment.Amount != "50000" || payment.Network != "eip155:84532" ||
			!strings.EqualFold(payment.Payer, owner.WalletAddress) ||
			!strings.HasPrefix(payment.TxHash, "0x") || err != nil || len(txHash) != 32 {
			t.Fatalf("invalid settled payment: %+v", payment)
		}
		if bought.Response == nil {
			t.Fatal("settled purchase omitted the merchant response")
		}
		upstream := bought.Response
		if upstream.Status != http.StatusOK || !strings.HasPrefix(upstream.Headers["content-type"], "application/json") ||
			upstream.Body.Ticker != "ETH" || upstream.Body.Close == "" {
			t.Fatalf("invalid market data response: %+v", upstream)
		}

		api.checkReplay(t, owner.APIKey, key, order, http.StatusOK, bought)
		path := purchasesPath + "/" + payment.ID
		var fetched purchaseEnvelope
		api.request(t, http.MethodGet, path, owner.APIKey, "", "", http.StatusOK, &fetched)
		if !reflect.DeepEqual(fetched, bought) {
			t.Fatal("owner GET differs from the settled purchase")
		}
		api.request(t, http.MethodGet, path, other.APIKey, "", "", http.StatusNotFound, nil)

		var problem struct {
			Code string `json:"code"`
		}
		api.request(t, http.MethodPost, purchasesPath, owner.APIKey, key, body(`{"ticker":"BTC"}`), http.StatusConflict, &problem)
		if problem.Code != "idempotency_conflict" {
			t.Fatalf("changed request problem code = %q, want idempotency_conflict", problem.Code)
		}
	})

	t.Run("gateway skips settlement after upstream failure", func(t *testing.T) {
		const key = "market-data-upstream-failure"
		order := body(`{"ticker":"ETH","fail":"1"}`)
		var problem struct {
			Code string `json:"code"`
		}
		api.request(t, http.MethodPost, purchasesPath, owner.APIKey, key, order, http.StatusBadGateway, &problem)
		if problem.Code != "payment_failed" {
			t.Fatalf("request returned problem %q, want payment_failed", problem.Code)
		}
		headers := api.request(t, http.MethodPost, purchasesPath, owner.APIKey, key, order, http.StatusBadGateway, &problem)
		if problem.Code != "payment_failed" || headers.Get("Idempotent-Replayed") != "true" {
			t.Fatalf("gateway failure did not replay: %s %v", problem.Code, headers)
		}
		var funds struct {
			Spent    string `json:"spent"`
			Reserved string `json:"reserved"`
		}
		api.request(t, http.MethodGet, "/v1/budget", owner.APIKey, "", "", http.StatusOK, &funds)
		if funds.Reserved != "0" || funds.Spent != "50000" {
			t.Fatalf("budget after merchant failure = %+v", funds)
		}
	})
}

type purchaseAPI struct {
	baseURL string
	client  *http.Client
}

type smokeAgent struct {
	Agent struct {
		ID string `json:"id"`
	} `json:"agent"`
	APIKey        string `json:"api_key"`
	WalletAddress string `json:"wallet_address"`
}

func (api purchaseAPI) createAgent(t *testing.T, adminToken, name string) smokeAgent {
	t.Helper()
	var agent smokeAgent
	api.request(t, http.MethodPost, "/v1/admin/agents", adminToken, "", fmt.Sprintf(`{"name":%q}`, name+" "+rand.Text()), http.StatusCreated, &agent)
	if agent.Agent.ID == "" || agent.APIKey == "" || agent.WalletAddress == "" {
		t.Fatal("agent creation omitted the API key or wallet address")
	}
	return agent
}

func (api purchaseAPI) checkReplay(t *testing.T, apiKey, key, body string, status int, original purchaseEnvelope) {
	t.Helper()
	var replay purchaseEnvelope
	headers := api.request(t, http.MethodPost, purchasesPath, apiKey, key, body, status, &replay)
	if headers.Get("Idempotent-Replayed") != "true" || !reflect.DeepEqual(replay, original) {
		t.Fatalf("replay did not return the original payment %q and its result", original.Payment.ID)
	}
}

func (api purchaseAPI) request(t *testing.T, method, path, token, key, body string, status int, result any) http.Header {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, api.baseURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := api.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status {
		// Report only the status and request ID since agent creation can return a bearer key.
		t.Fatalf("%s %s: HTTP %d, want %d (request ID %q)", method, path, resp.StatusCode, status, resp.Header.Get("X-Request-Id"))
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			t.Fatalf("decode %s %s response: %v", method, path, err)
		}
	}
	return resp.Header
}
