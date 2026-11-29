package mockfac_test

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// Fixed test values. The key is a throwaway test key, never funded anywhere.
const (
	testKeyHex = "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"
	testPayTo  = "0x209693Bc6afc0C5328bA36FaF03C514EF312287C"
	testAmount = money.Amount(50000)
)

var testNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func testKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := crypto.HexToECDSA(testKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func requirements() x402.PaymentRequirements {
	return x402.PaymentRequirements{
		Scheme: x402.SchemeExact, Network: x402.NetworkBaseSepolia, Amount: testAmount,
		Asset: x402.USDCBaseSepolia, PayTo: testPayTo, MaxTimeoutSeconds: 60,
		Extra: x402.Extra{Name: evm.BaseSepoliaUSDCName, Version: evm.BaseSepoliaUSDCVersion},
	}
}

// signedRequest returns a /verify body whose authorization pays requirements() and is signed by key.
// mutate runs on the authorization before signing, so the signature stays valid for the changed terms.
func signedRequest(t *testing.T, key *ecdsa.PrivateKey, nonce byte, mutate func(*x402.Authorization)) mockfac.Request {
	t.Helper()
	var n [32]byte
	n[31] = nonce
	n[0] = 0xab
	auth := x402.Authorization{
		From:        crypto.PubkeyToAddress(key.PublicKey).Hex(),
		To:          testPayTo,
		Value:       testAmount,
		ValidAfter:  0,
		ValidBefore: x402.TimestampOf(testNow.Add(60 * time.Second)),
		Nonce:       "0x" + hex.EncodeToString(n[:]),
	}
	if mutate != nil {
		mutate(&auth)
	}
	return mockfac.Request{
		X402Version: x402.Version,
		PaymentPayload: x402.PaymentPayload{
			X402Version: x402.Version,
			Accepted:    requirements(),
			Payload:     x402.ExactPayload{Signature: sign(t, key, auth), Authorization: auth},
		},
		PaymentRequirements: requirements(),
	}
}

func sign(t *testing.T, key *ecdsa.PrivateKey, a x402.Authorization) string {
	t.Helper()
	var n [32]byte
	b, err := hex.DecodeString(a.Nonce[2:])
	if err != nil {
		t.Fatal(err)
	}
	copy(n[:], b)
	ea := evm.Authorization{
		From: crypto.PubkeyToAddress(key.PublicKey), To: common.HexToAddress(a.To), Value: a.Value,
		ValidAfter: int64(a.ValidAfter), ValidBefore: int64(a.ValidBefore), Nonce: n,
	}
	digest, err := evm.TypedDataHash(evm.BaseSepoliaUSDCDomain(), ea)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := evm.SignDigest(digest, key)
	if err != nil {
		t.Fatal(err)
	}
	return "0x" + hex.EncodeToString(sig)
}

// newTestRouter returns the mock's router, its facilitator and the fake clock it runs on (starting at testNow).
func newTestRouter(t *testing.T, opts ...func(*mockfac.Deps)) (*gin.Engine, *mockfac.Facilitator, *clock.Fake) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	clk := clock.NewFake(testNow)
	ready := httpapi.NewReadiness()
	ready.Set(true)
	fac := mockfac.NewFacilitator(clk)
	deps := mockfac.Deps{Log: slog.New(slog.NewJSONHandler(io.Discard, nil)), Clock: clk, Ready: ready, Facilitator: fac}
	for _, o := range opts {
		o(&deps)
	}
	return mockfac.NewRouter(deps), fac, clk
}

// do sends method path with body (marshalled to JSON unless it is already []byte) and decodes into out.
func do(t *testing.T, r http.Handler, method, path string, body, out any) int {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, path, w.Body.String(), err)
		}
	}
	return w.Code
}
