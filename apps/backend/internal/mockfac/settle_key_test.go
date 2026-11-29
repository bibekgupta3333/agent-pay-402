package mockfac_test

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// TestSettleKeysByPayerAndNonce: two payers may use the same nonce, as on the USDC contract; each
// settles, and the record answers per (payer, nonce).
func TestSettleKeysByPayerAndNonce(t *testing.T) {
	_, fac, _ := newTestRouter(t)
	keyA := testKey(t)
	keyB, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	reqA := signedRequest(t, keyA, 30, nil)
	reqB := signedRequest(t, keyB, 30, nil)
	if reqA.PaymentPayload.Payload.Authorization.Nonce != reqB.PaymentPayload.Payload.Authorization.Nonce {
		t.Fatal("test setup: nonces differ")
	}
	var nonce [32]byte
	copy(nonce[:], common.FromHex(reqA.PaymentPayload.Payload.Authorization.Nonce))
	payerA, payerB := crypto.PubkeyToAddress(keyA.PublicKey), crypto.PubkeyToAddress(keyB.PublicKey)

	if s := fac.Settle(reqA); !s.Success {
		t.Fatalf("settle A = %+v", s)
	}
	if !fac.AuthorizationState(payerA, nonce) || fac.AuthorizationState(payerB, nonce) {
		t.Fatal("after A settles, only A's authorization may read used")
	}
	if s := fac.Settle(reqB); !s.Success {
		t.Fatalf("settle B with the same nonce = %+v, want success", s)
	}
	if !fac.AuthorizationState(payerB, nonce) {
		t.Fatal("B's authorization unused after B settled")
	}
}
