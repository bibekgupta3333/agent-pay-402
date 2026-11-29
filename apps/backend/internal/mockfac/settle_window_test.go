package mockfac_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// TestSettleRechecksWindowAtSettleTime: an authorization valid at /verify time but inside the 6 s margin
// by /settle time is refused, and the nonce stays unused (the window is checked on the clock at settle).
func TestSettleRechecksWindowAtSettleTime(t *testing.T) {
	r, fac, clk := newTestRouter(t)
	key := testKey(t)
	req := signedRequest(t, key, 20, nil) // validBefore = testNow + 60 s

	var v mockfac.VerifyResponse
	do(t, r, http.MethodPost, "/verify", req, &v)
	if !v.IsValid {
		t.Fatalf("verify = %+v, want valid", v)
	}

	clk.Advance(55 * time.Second) // 5 s left: under x402.MinValidity
	var s x402.SettlementResponse
	do(t, r, http.MethodPost, "/settle", req, &s)
	if s.Success || s.ErrorReason != mockfac.ReasonValidBefore || s.Transaction != "" {
		t.Fatalf("settle = %+v, want %s with no transaction", s, mockfac.ReasonValidBefore)
	}
	var nonce [32]byte
	copy(nonce[:], common.FromHex(req.PaymentPayload.Payload.Authorization.Nonce))
	if fac.AuthorizationState(crypto.PubkeyToAddress(key.PublicKey), nonce) {
		t.Fatal("a settle refused for its window recorded the nonce")
	}
}
