package evm

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// vector is testdata/x402_exact_evm_vector.json: the x402 spec example on the Base Sepolia USDC domain.
type vector struct {
	Domain struct {
		Name              string `json:"name"`
		Version           string `json:"version"`
		ChainID           uint64 `json:"chainId"`
		VerifyingContract string `json:"verifyingContract"`
	} `json:"domain"`
	Authorization struct {
		From        string `json:"from"`
		To          string `json:"to"`
		Value       string `json:"value"`
		ValidAfter  string `json:"validAfter"`
		ValidBefore string `json:"validBefore"`
		Nonce       string `json:"nonce"`
	} `json:"authorization"`
	DomainSeparator string `json:"domainSeparator"`
	Digest          string `json:"digest"`
	Signature       string `json:"signature"`
}

// loadVector returns the domain, authorization and the raw vector.
func loadVector(t *testing.T) (Domain, Authorization, vector) {
	t.Helper()
	raw, err := os.ReadFile("testdata/x402_exact_evm_vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	d := Domain{
		Name: v.Domain.Name, Version: v.Domain.Version, ChainID: v.Domain.ChainID,
		VerifyingContract: common.HexToAddress(v.Domain.VerifyingContract),
	}
	value, err := money.ParseUnits(v.Authorization.Value)
	if err != nil {
		t.Fatal(err)
	}
	a := Authorization{
		From:        common.HexToAddress(v.Authorization.From),
		To:          common.HexToAddress(v.Authorization.To),
		Value:       value,
		ValidAfter:  mustInt(t, v.Authorization.ValidAfter),
		ValidBefore: mustInt(t, v.Authorization.ValidBefore),
		Nonce:       common.HexToHash(v.Authorization.Nonce),
	}
	return d, a, v
}

func mustInt(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTypedDataHashVector reproduces the on-chain DOMAIN_SEPARATOR, the digest computed by an independent
// EIP-712 implementation, and recovers the spec's example signature to its payer.
func TestTypedDataHashVector(t *testing.T) {
	d, a, v := loadVector(t)
	if d != BaseSepoliaUSDCDomain() {
		t.Fatalf("vector domain %+v != BaseSepoliaUSDCDomain() %+v", d, BaseSepoliaUSDCDomain())
	}
	sep, err := d.Separator()
	if err != nil {
		t.Fatal(err)
	}
	if sep.Hex() != v.DomainSeparator {
		t.Errorf("domain separator = %s, want %s", sep.Hex(), v.DomainSeparator)
	}
	digest, err := TypedDataHash(d, a)
	if err != nil {
		t.Fatal(err)
	}
	if digest.Hex() != v.Digest {
		t.Errorf("digest = %s, want %s", digest.Hex(), v.Digest)
	}
	got, err := RecoverSigner(digest, hexutil.MustDecode(v.Signature))
	if err != nil {
		t.Fatal(err)
	}
	if got != a.From {
		t.Errorf("recovered %s, want %s", got.Hex(), a.From.Hex())
	}
}

// TestTypedDataHashCoversEveryField proves each field feeds the digest, including the mainnet name trap.
func TestTypedDataHashCoversEveryField(t *testing.T) {
	d, a, v := loadVector(t)
	mutations := map[string]func(*Domain, *Authorization){
		"name USD Coin": func(d *Domain, _ *Authorization) { d.Name = "USD Coin" },
		"version":       func(d *Domain, _ *Authorization) { d.Version = "1" },
		"chain mainnet": func(d *Domain, _ *Authorization) { d.ChainID = 8453 },
		"contract":      func(d *Domain, _ *Authorization) { d.VerifyingContract[19] ^= 1 },
		"from":          func(_ *Domain, a *Authorization) { a.From[0] ^= 1 },
		"to":            func(_ *Domain, a *Authorization) { a.To[0] ^= 1 },
		"value":         func(_ *Domain, a *Authorization) { a.Value++ },
		"validAfter":    func(_ *Domain, a *Authorization) { a.ValidAfter++ },
		"validBefore":   func(_ *Domain, a *Authorization) { a.ValidBefore++ },
		"nonce":         func(_ *Domain, a *Authorization) { a.Nonce[31] ^= 1 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			dd, aa := d, a
			mutate(&dd, &aa)
			h, err := TypedDataHash(dd, aa)
			if err != nil {
				t.Fatal(err)
			}
			if h.Hex() == v.Digest {
				t.Fatal("digest unchanged")
			}
		})
	}
}

func TestTypedDataHashRejectsInvalidInput(t *testing.T) {
	d, a, _ := loadVector(t)
	domains := map[string]func(*Domain){
		"empty name":    func(d *Domain) { d.Name = "" },
		"empty version": func(d *Domain) { d.Version = "" },
		"zero chain":    func(d *Domain) { d.ChainID = 0 },
		"zero contract": func(d *Domain) { d.VerifyingContract = common.Address{} },
	}
	for name, mutate := range domains {
		dd := d
		mutate(&dd)
		if _, err := TypedDataHash(dd, a); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	auths := map[string]func(*Authorization){
		"negative value":       func(a *Authorization) { a.Value = -1 },
		"negative validAfter":  func(a *Authorization) { a.ValidAfter = -1 },
		"negative validBefore": func(a *Authorization) { a.ValidBefore = -1 },
	}
	for name, mutate := range auths {
		aa := a
		mutate(&aa)
		if _, err := TypedDataHash(d, aa); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
