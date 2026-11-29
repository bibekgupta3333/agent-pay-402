package signer

import (
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestSignerRefusesForeignDomain(t *testing.T) {
	store, mk := NewMemoryKeyStore(), masterKey(7)
	addr := newWallet(t, store, mk, agentA)
	s := newSigner(t, store, mk, nil)
	other := common.HexToAddress("0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913") // USDC on Base mainnet

	cases := map[string]func(*Request){
		"mainnet network":             func(r *Request) { r.Network = "eip155:8453" },
		"legacy network name":         func(r *Request) { r.Network = "base-sepolia" },
		"other asset":                 func(r *Request) { r.Asset = other },
		"mainnet name USD Coin":       func(r *Request) { r.Domain.Name = "USD Coin" },
		"version 1":                   func(r *Request) { r.Domain.Version = "1" },
		"mainnet chain id":            func(r *Request) { r.Domain.ChainID = 8453 },
		"domain contract differs":     func(r *Request) { r.Domain.VerifyingContract = other },
		"asset and domain both other": func(r *Request) { r.Asset, r.Domain.VerifyingContract = other, other },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := request(t, addr)
			mutate(&req)
			sig, err := s.SignAuthorization(t.Context(), agentA, req)
			if !errors.Is(err, ErrNotAllowlisted) || sig != nil {
				t.Fatalf("sig %x, err = %v; want ErrNotAllowlisted", sig, err)
			}
		})
	}

	// Control: the unmodified Base Sepolia USDC request is signed, so the refusals above are the allowlist.
	if _, err := s.SignAuthorization(t.Context(), agentA, request(t, addr)); err != nil {
		t.Fatalf("allowlisted request refused: %v", err)
	}
}
