package mockfac_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// TestRPCWithGethClient: go-ethereum's rpc.Client (what the reconciler is wired with) reads
// authorizationState from the fake chain view unchanged (D-04).
func TestRPCWithGethClient(t *testing.T) {
	r, fac, _ := newTestRouter(t)
	srv := httptest.NewServer(r)
	defer srv.Close()
	client, err := rpc.DialHTTP(srv.URL + "/rpc")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	key := testKey(t)
	req := signedRequest(t, key, 4, nil)
	nonce := common.FromHex(req.PaymentPayload.Payload.Authorization.Nonce)
	data := append(append(mockfac.AuthorizationStateSelector(),
		common.LeftPadBytes(crypto.PubkeyToAddress(key.PublicKey).Bytes(), 32)...), nonce...)
	args := map[string]any{"to": common.HexToAddress(x402.USDCBaseSepolia), "data": hexutil.Bytes(data)}

	read := func() bool {
		var out hexutil.Bytes
		if err := client.CallContext(context.Background(), &out, "eth_call", args, "latest"); err != nil {
			t.Fatal(err)
		}
		return len(out) == 32 && out[31] == 1
	}
	if read() {
		t.Fatal("used before settle")
	}
	if s := fac.Settle(req); !s.Success {
		t.Fatalf("settle = %+v", s)
	}
	if !read() {
		t.Fatal("unused after settle")
	}
	var chainID hexutil.Uint64
	if err := client.CallContext(context.Background(), &chainID, "eth_chainId"); err != nil || chainID != 84532 {
		t.Fatalf("eth_chainId = %d, %v", chainID, err)
	}
}
