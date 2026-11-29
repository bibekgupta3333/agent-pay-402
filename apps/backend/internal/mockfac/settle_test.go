package mockfac_test

import (
	"net/http"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// TestMockSettleRejectsReusedNonce: the second settle of one authorization fails like the USDC contract
// (D-16), and /verify then reports the nonce as used.
func TestMockSettleRejectsReusedNonce(t *testing.T) {
	r, _, _ := newTestRouter(t)
	key := testKey(t)
	payer := crypto.PubkeyToAddress(key.PublicKey)
	req := signedRequest(t, key, 7, nil)

	var first x402.SettlementResponse
	if code := do(t, r, http.MethodPost, "/settle", req, &first); code != http.StatusOK {
		t.Fatalf("first settle: status %d", code)
	}
	var nonce [32]byte
	copy(nonce[:], common.FromHex(req.PaymentPayload.Payload.Authorization.Nonce))
	wantTx := mockfac.TxHash(payer, nonce).Hex()
	if !first.Success || first.Transaction != wantTx || first.Payer != payer.Hex() ||
		first.Network != x402.NetworkBaseSepolia || first.Amount == nil || *first.Amount != testAmount {
		t.Fatalf("first settle = %+v, want success with tx %s", first, wantTx)
	}

	var second x402.SettlementResponse
	if code := do(t, r, http.MethodPost, "/settle", req, &second); code != http.StatusOK {
		t.Fatalf("second settle: status %d", code)
	}
	if second.Success || second.ErrorReason != mockfac.ReasonNonceUsed || second.Transaction != "" {
		t.Fatalf("second settle = %+v, want %s with no transaction", second, mockfac.ReasonNonceUsed)
	}

	var v mockfac.VerifyResponse
	do(t, r, http.MethodPost, "/verify", req, &v)
	if v.IsValid || v.InvalidReason != mockfac.ReasonNonceUsed {
		t.Fatalf("verify after settle = %+v, want %s", v, mockfac.ReasonNonceUsed)
	}

	// A different nonce from the same payer is a different authorization and settles.
	var other x402.SettlementResponse
	do(t, r, http.MethodPost, "/settle", signedRequest(t, key, 8, nil), &other)
	if !other.Success {
		t.Fatalf("settle with a new nonce = %+v", other)
	}
}

// TestSettleConcurrentOnlyOneWins: the check and the record are one critical section, so concurrent
// settles of one authorization produce exactly one success.
func TestSettleConcurrentOnlyOneWins(t *testing.T) {
	_, fac, _ := newTestRouter(t)
	req := signedRequest(t, testKey(t), 9, nil)
	const n = 50
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if fac.Settle(req).Success {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d settles succeeded, want exactly 1", wins)
	}
}

// TestSettleReverifies: an invalid authorization is never recorded, so it cannot burn the nonce.
func TestSettleReverifies(t *testing.T) {
	r, fac, _ := newTestRouter(t)
	key := testKey(t)
	req := signedRequest(t, key, 10, func(a *x402.Authorization) { a.Value = testAmount - 1 })
	var got x402.SettlementResponse
	do(t, r, http.MethodPost, "/settle", req, &got)
	if got.Success || got.ErrorReason != mockfac.ReasonValueMismatch || got.Transaction != "" {
		t.Fatalf("settle = %+v, want %s", got, mockfac.ReasonValueMismatch)
	}
	var nonce [32]byte
	copy(nonce[:], common.FromHex(req.PaymentPayload.Payload.Authorization.Nonce))
	if fac.AuthorizationState(crypto.PubkeyToAddress(key.PublicKey), nonce) {
		t.Fatal("a rejected settle recorded the nonce")
	}
}

func TestSettleMalformedBodyIs400(t *testing.T) {
	r, _, _ := newTestRouter(t)
	var got x402.SettlementResponse
	if code := do(t, r, http.MethodPost, "/settle", []byte("not json"), &got); code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", code)
	}
	if got.Success || got.ErrorReason != mockfac.ReasonInvalidPayload || got.Network != x402.NetworkBaseSepolia {
		t.Fatalf("settle = %+v", got)
	}
}
