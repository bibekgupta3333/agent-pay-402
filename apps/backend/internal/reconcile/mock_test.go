package reconcile_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

func TestAuthorizationStateMock(t *testing.T) {
	raw, err := os.ReadFile("../evm/testdata/x402_exact_evm_vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var signed x402.ExactPayload
	if err := json.Unmarshal(raw, &signed); err != nil {
		t.Fatal(err)
	}
	auth := signed.Authorization
	clk := clock.NewFake(time.Unix(int64(auth.ValidBefore)-30, 0))
	fac := mockfac.NewFacilitator(clk)
	router := mockfac.NewRouter(mockfac.Deps{
		Clock: clk, Facilitator: fac, Ready: &httpapi.Readiness{},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	var reader reconcile.AuthorizationReader = newReader(t, router)
	check := func(payer common.Address, nonce [32]byte, want bool) {
		t.Helper()
		used, err := reader.AuthorizationState(t.Context(), payer, nonce, nil)
		if err != nil || used != want {
			t.Fatalf("mock AuthorizationState = %t, %v, want %t", used, err, want)
		}
	}

	from := common.HexToAddress(auth.From)
	to := common.HexToAddress(auth.To)
	key := common.HexToHash(auth.Nonce)
	check(from, key, false)
	requirements := x402.PaymentRequirements{
		Scheme: "exact", Network: x402.NetworkBaseSepolia, Asset: x402.USDCBaseSepolia,
		Amount: auth.Value, PayTo: auth.To, MaxTimeoutSeconds: 60, Extra: x402.Extra{Name: "USDC", Version: "2"},
	}
	result := fac.Settle(mockfac.Request{
		X402Version: x402.Version, PaymentRequirements: requirements,
		PaymentPayload: x402.PaymentPayload{X402Version: x402.Version, Accepted: requirements, Payload: signed},
	})
	if !result.Success {
		t.Fatalf("mock settle failed: %+v", result)
	}
	check(from, key, true)
	check(to, key, false)
	key[0] ^= 1
	check(from, key, false)
}
