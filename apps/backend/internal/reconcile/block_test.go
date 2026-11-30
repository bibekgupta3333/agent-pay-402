package reconcile_test

import (
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
)

var baseSepoliaChainID = exchange{"eth_chainId", "[]", `"result":"0x14a34"`}

func TestConfirmedBlock(t *testing.T) {
	tip := exchange{"eth_blockNumber", "[]", `"result":"0x2a"`}
	for _, tc := range []struct {
		name    string
		replies []exchange
		wantErr bool
	}{
		{
			name:    "two blocks behind tip",
			replies: []exchange{tip, {"eth_getBlockByNumber", `["0x28",false]`, `"result":{"number":"0x28","timestamp":"0x64"}`}},
		},
		{
			name:    "chain too short",
			replies: []exchange{{"eth_blockNumber", "[]", `"result":"0x1"`}},
			wantErr: true,
		},
		{
			name:    "missing header",
			replies: []exchange{tip, {"eth_getBlockByNumber", `["0x28",false]`, `"result":null`}},
			wantErr: true,
		},
		{
			name:    "wrong block",
			replies: []exchange{tip, {"eth_getBlockByNumber", `["0x28",false]`, `"result":{"number":"0x29","timestamp":"0x64"}`}},
			wantErr: true,
		},
		{
			name:    "missing timestamp",
			replies: []exchange{tip, {"eth_getBlockByNumber", `["0x28",false]`, `"result":{"number":"0x28"}`}},
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := replay(t, append([]exchange{baseSepoliaChainID}, tc.replies...)...).ConfirmedBlock(t.Context())
			want := reconcile.Block{Number: 40, Timestamp: time.Unix(100, 0).UTC()}
			if tc.wantErr {
				want = reconcile.Block{}
			}
			if (err != nil) != tc.wantErr || got != want {
				t.Fatalf("ConfirmedBlock = %+v, %v, want %+v, error=%t", got, err, want, tc.wantErr)
			}
		})
	}
}

func TestConfirmedBlockRejectsWrongChain(t *testing.T) {
	reader := replay(t, exchange{"eth_chainId", "[]", `"result":"0x1"`})
	if _, err := reader.ConfirmedBlock(t.Context()); err == nil {
		t.Fatal("confirmed block accepted a non-Base-Sepolia RPC")
	}
}
