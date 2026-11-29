package signer

import (
	"context"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
)

// countingStore records how often the signer loads a key.
type countingStore struct {
	KeyStore
	gets int
}

func (c *countingStore) Get(ctx context.Context, agentID string) (EncryptedKey, error) {
	c.gets++
	return c.KeyStore.Get(ctx, agentID)
}

func TestSignerRefusesInvalidAuthorization(t *testing.T) {
	mk := masterKey(7)
	store := &countingStore{KeyStore: NewMemoryKeyStore()}
	addr := newWallet(t, store, mk, agentA)
	s := newSigner(t, store, mk, nil)

	cases := map[string]func(*evm.Authorization){
		"zero nonce":            func(a *evm.Authorization) { a.Nonce = [32]byte{} },
		"zero to":               func(a *evm.Authorization) { a.To = common.Address{} },
		"from equals to":        func(a *evm.Authorization) { a.To = a.From },
		"zero value":            func(a *evm.Authorization) { a.Value = 0 },
		"negative value":        func(a *evm.Authorization) { a.Value = -5 },
		"validBefore == after":  func(a *evm.Authorization) { a.ValidBefore = a.ValidAfter },
		"validBefore < after":   func(a *evm.Authorization) { a.ValidBefore = a.ValidAfter - 1 },
		"validAfter pre-epoch":  func(a *evm.Authorization) { a.ValidAfter = -10 },
		"zero from (not agent)": func(a *evm.Authorization) { a.From = common.Address{} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := request(t, addr)
			mutate(&req.Authorization)
			store.gets = 0
			sig, err := s.SignAuthorization(t.Context(), agentA, req)
			if !errors.Is(err, evm.ErrInvalidAuthorization) || sig != nil {
				t.Fatalf("sig %x, err = %v; want ErrInvalidAuthorization", sig, err)
			}
			if store.gets != 0 {
				t.Fatalf("key loaded %d times before validation", store.gets)
			}
		})
	}
	store.gets = 0
	if _, err := s.SignAuthorization(t.Context(), agentA, request(t, addr)); err != nil || store.gets != 1 {
		t.Fatalf("control request: err %v, gets %d", err, store.gets)
	}
}
