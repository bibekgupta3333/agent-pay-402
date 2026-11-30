//go:build integration

package test_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestSettleLostResponseReconcilesToSettled uses the running mock stack with
// scenarios enabled. Set AGENTPAY_BASE_URL and AGENTPAY_MOCKFAC_URL to run it.
func TestSettleLostResponseReconcilesToSettled(t *testing.T) {
	baseURL := strings.TrimRight(os.Getenv("AGENTPAY_BASE_URL"), "/")
	mockURL := strings.TrimRight(os.Getenv("AGENTPAY_MOCKFAC_URL"), "/")
	if baseURL == "" || mockURL == "" {
		t.Skip("set AGENTPAY_BASE_URL and AGENTPAY_MOCKFAC_URL to the disposable mock stack")
	}
	admin := os.Getenv("AGENTPAY_ADMIN_TOKEN")
	if admin == "" {
		admin = "dev-admin-token"
	}
	api := purchaseAPI{baseURL: baseURL, client: &http.Client{Timeout: 15 * time.Second}}
	t.Cleanup(api.client.CloseIdleConnections)
	mock := purchaseAPI{baseURL: mockURL, client: api.client}
	agent := api.createAgent(t, admin, "Lost settlement response buyer")
	api.request(t, http.MethodPost, "/v1/admin/agents/"+agent.Agent.ID+"/fund", admin,
		"lost-response-fund", `{"amount":"1000000"}`, http.StatusOK, nil)
	var catalog struct {
		Data []struct{ ID, Name string }
	}
	api.request(t, http.MethodGet, "/v1/services", agent.APIKey, "", "", http.StatusOK, &catalog)
	var serviceID string
	for _, service := range catalog.Data {
		if service.Name == "Market data API" {
			serviceID = service.ID
			break
		}
	}
	if serviceID == "" {
		t.Fatal("market data service missing from catalog")
	}

	mock.request(t, http.MethodPost, "/_scenario", "", "", `{"name":"settle_lost_response","count":1}`, http.StatusOK, nil)
	const key = "lost-settlement-response"
	order := fmt.Sprintf(`{"service_id":%q,"request":{"method":"GET","path":"/","query":{"ticker":"ETH"}},"max_amount":"50000"}`, serviceID)
	var initial purchaseEnvelope
	api.request(t, http.MethodPost, purchasesPath, agent.APIKey, key, order, http.StatusAccepted, &initial)
	if initial.Payment.ID == "" || initial.Payment.State != "UNKNOWN" || initial.Payment.TxHash != "" || initial.Response != nil {
		t.Fatalf("expected hashless UNKNOWN after losing the response, got %+v", initial)
	}

	terminal := waitForReconciledReplay(t, api, agent.APIKey, key, order, initial.Payment.ID)
	var loaded purchaseEnvelope
	api.request(t, http.MethodGet, purchasesPath+"/"+initial.Payment.ID, agent.APIKey, "", "", http.StatusOK, &loaded)
	if loaded.Payment != terminal.Payment || loaded.Response != nil {
		t.Fatalf("persisted payment differs from reconciled replay: %+v", loaded)
	}
	var funds struct{ Reserved, Spent string }
	api.request(t, http.MethodGet, "/v1/budget", agent.APIKey, "", "", http.StatusOK, &funds)
	if funds.Reserved != "0" || funds.Spent != "50000" {
		t.Fatalf("expected exactly one settled budget movement, got %+v", funds)
	}

	const usedTopic = "0x98de503528ee59b575ef0c0a2576a82497bfc029a5685b209e9ec333479b10a5"
	payerTopic := "0x000000000000000000000000" + strings.TrimPrefix(strings.ToLower(agent.WalletAddress), "0x")
	query := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"eth_getLogs","params":[{"fromBlock":"earliest","toBlock":"latest","topics":[%q,%q]}]}`,
		usedTopic, payerTopic)
	var chain struct {
		Result []struct{ TransactionHash string }
		Error  *struct{ Message string }
	}
	mock.request(t, http.MethodPost, "/rpc", "", "", query, http.StatusOK, &chain)
	if chain.Error != nil || len(chain.Result) != 1 || chain.Result[0].TransactionHash != terminal.Payment.TxHash {
		t.Fatalf("expected one mock settlement matching the reconciled transaction: %+v", chain)
	}
}

func waitForReconciledReplay(t *testing.T, api purchaseAPI, apiKey, key, body, paymentID string) purchaseEnvelope {
	t.Helper()
	// The purchase lease lasts a minute. Prove the terminal replay appears while it would still be active.
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("no terminal replay for payment %s within 40s", paymentID)
		case <-ticker.C:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, api.baseURL+purchasesPath, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Idempotency-Key", key)
		resp, err := api.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var reply purchaseEnvelope
		err = json.NewDecoder(resp.Body).Decode(&reply)
		_ = resp.Body.Close()
		if err != nil || resp.Header.Get("Idempotent-Replayed") != "true" || reply.Payment.ID != paymentID {
			t.Fatalf("unexpected replay HTTP %d: %+v, %v", resp.StatusCode, reply, err)
		}
		if resp.StatusCode == http.StatusOK && reply.Payment.State == "SETTLED" && reply.Payment.TxHash != "" && reply.Response == nil {
			return reply
		}
		if resp.StatusCode != http.StatusAccepted || reply.Payment.State != "UNKNOWN" {
			t.Fatalf("unexpected payment while waiting, HTTP %d: %+v", resp.StatusCode, reply)
		}
	}
}
