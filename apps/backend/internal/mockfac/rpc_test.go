package mockfac_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  string          `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func authStateCall(to string, payer common.Address, nonce string) map[string]any {
	data := "0x" + hex.EncodeToString(mockfac.AuthorizationStateSelector()) +
		hex.EncodeToString(common.LeftPadBytes(payer.Bytes(), 32)) + strings.TrimPrefix(nonce, "0x")
	return map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "eth_call",
		"params": []any{map[string]any{"to": to, "data": data}, "latest"},
	}
}

func rpcCall(t *testing.T, h http.Handler, body any) rpcReply {
	t.Helper()
	var got rpcReply
	if code := do(t, h, http.MethodPost, "/rpc", body, &got); code != http.StatusOK {
		t.Fatalf("rpc status %d", code)
	}
	return got
}

func TestSelectorMatchesChain(t *testing.T) {
	// x402-protocol.md §4: verified live on Base Sepolia.
	if got := hex.EncodeToString(mockfac.AuthorizationStateSelector()); got != "e94a0102" {
		t.Fatalf("selector = %s", got)
	}
}

// TestRPCAuthorizationStateBeforeAndAfterSettle: the fake chain view reads the settlement record.
func TestRPCAuthorizationStateBeforeAndAfterSettle(t *testing.T) {
	r, _, _ := newTestRouter(t)
	key := testKey(t)
	payer := crypto.PubkeyToAddress(key.PublicKey)
	req := signedRequest(t, key, 3, nil)
	call := authStateCall(strings.ToLower(x402.USDCBaseSepolia), payer, req.PaymentPayload.Payload.Authorization.Nonce)

	if got := rpcCall(t, r, call); got.Error != nil || got.Result != mockfac.EncodeBool(false) {
		t.Fatalf("before settle: %+v", got)
	}
	var s x402.SettlementResponse
	do(t, r, http.MethodPost, "/settle", req, &s)
	if !s.Success {
		t.Fatalf("settle = %+v", s)
	}
	got := rpcCall(t, r, call)
	if got.Error != nil || got.Result != mockfac.EncodeBool(true) || string(got.ID) != "1" || got.JSONRPC != "2.0" {
		t.Fatalf("after settle: %+v", got)
	}
	// Another payer with the same nonce is a different authorization.
	other := authStateCall(x402.USDCBaseSepolia, common.HexToAddress(testPayTo), req.PaymentPayload.Payload.Authorization.Nonce)
	if got := rpcCall(t, r, other); got.Result != mockfac.EncodeBool(false) {
		t.Fatalf("other payer: %+v", got)
	}
}

func TestRPCRejects(t *testing.T) {
	payer := crypto.PubkeyToAddress(testKey(t).PublicKey)
	nonce := "0x" + strings.Repeat("11", 32)
	wrongTo := authStateCall(testPayTo, payer, nonce)
	shortData := authStateCall(x402.USDCBaseSepolia, payer, nonce)
	shortData["params"].([]any)[0].(map[string]any)["data"] = "0xe94a0102"
	conflicting := authStateCall(x402.USDCBaseSepolia, payer, nonce)
	conflicting["params"].([]any)[0].(map[string]any)["input"] = "0x70a08231" + strings.Repeat("00", 64)
	balanceOf := authStateCall(x402.USDCBaseSepolia, payer, nonce)
	balanceOf["params"].([]any)[0].(map[string]any)["data"] = "0x70a08231" + strings.Repeat("00", 64)
	tests := []struct {
		name string
		body any
		code int
	}{
		{"not USDC", wrongTo, -32000},
		{"short calldata", shortData, -32000},
		{"other selector", balanceOf, -32000},
		{"data and input differ", conflicting, -32602},
		{"not json", []byte(`{"jsonrpc":`), -32700},
		{"trailing data", []byte(`{"jsonrpc":"2.0","id":1,"method":"eth_chainId"} x`), -32700},
		{"no params", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "eth_call"}, -32602},
		{"invalid receipt hash", map[string]any{"jsonrpc": "2.0", "id": 3, "method": "eth_getTransactionReceipt", "params": []any{"0x00"}}, -32602},
		{"full block not supported", map[string]any{"jsonrpc": "2.0", "id": 4, "method": "eth_getBlockByNumber", "params": []any{"latest", true}}, -32602},
		{"unknown method", map[string]any{"jsonrpc": "2.0", "id": 5, "method": "eth_sendRawTransaction"}, -32601},
		{"not 2.0", map[string]any{"jsonrpc": "1.0", "id": 6, "method": "eth_chainId"}, -32600},
		{"batch", []byte(`[{"jsonrpc":"2.0","id":1,"method":"eth_chainId"}]`), -32600},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, _, _ := newTestRouter(t)
			got := rpcCall(t, r, tc.body)
			if got.Error == nil || got.Error.Code != tc.code || got.Result != "" {
				t.Fatalf("reply = %+v, want error %d", got, tc.code)
			}
		})
	}
}

func TestRPCChainID(t *testing.T) {
	r, _, _ := newTestRouter(t)
	got := rpcCall(t, r, map[string]any{"jsonrpc": "2.0", "id": "a", "method": "eth_chainId"})
	if got.Error != nil || got.Result != "0x14a34" || string(got.ID) != `"a"` {
		t.Fatalf("eth_chainId = %+v", got)
	}
}

func TestDecodeAuthorizationStateCallRejectsDirtyAddressWord(t *testing.T) {
	data := append(mockfac.AuthorizationStateSelector(), make([]byte, 64)...)
	data[4] = 1 // a high byte of the address word
	if _, _, err := mockfac.DecodeAuthorizationStateCall(data); !errors.Is(err, mockfac.ErrUnsupportedCall) {
		t.Fatalf("err = %v", err)
	}
}
