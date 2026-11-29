package evm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
)

// *rpc.Client is what production wires in; make sure it still satisfies the narrow interface.
var _ RPCCaller = (*rpc.Client)(nil)

// fakeRPC answers eth_chainId and eth_call for name()/version() by selector. No network.
type fakeRPC struct {
	mu      sync.Mutex
	chainID uint64
	returns map[string][]byte // selector hex → ABI-encoded return
	err     error
	calls   int
}

func (f *fakeRPC) CallContext(_ context.Context, result any, method string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return f.err
	}
	switch method {
	case "eth_chainId":
		*result.(*hexutil.Uint64) = hexutil.Uint64(f.chainID)
		return nil
	case "eth_call":
		call := args[0].(callArgs)
		if len(args) != 2 || args[1] != "latest" {
			return fmt.Errorf("unexpected eth_call args %v", args)
		}
		out, ok := f.returns[hexutil.Encode(call.Data)]
		if !ok {
			return errors.New("execution reverted")
		}
		*result.(*hexutil.Bytes) = out
		return nil
	}
	return fmt.Errorf("unexpected method %s", method)
}

func usdcRPC(name string) *fakeRPC {
	return &fakeRPC{
		chainID: BaseSepoliaChainID,
		returns: map[string][]byte{
			"0x06fdde03": encodeString(name), // name()
			"0x54fd4d50": encodeString("2"),  // version()
		},
	}
}

func TestRPCDomainReaderReadsBaseSepoliaUSDC(t *testing.T) {
	want := BaseSepoliaUSDCDomain()
	d, err := NewRPCDomainReader(usdcRPC("USDC"), 0).ReadDomain(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	if d != want {
		t.Fatalf("domain = %+v, want %+v", d, want)
	}
}

func TestRPCDomainReaderErrors(t *testing.T) {
	garbage := usdcRPC("USDC")
	garbage.returns["0x54fd4d50"] = []byte{1, 2, 3}
	failing := usdcRPC("USDC")
	failing.err = errors.New("rpc down")
	for name, c := range map[string]*fakeRPC{"garbage version": garbage, "rpc error": failing} {
		if _, err := NewRPCDomainReader(c, 0).ReadDomain(t.Context(), BaseSepoliaUSDCDomain()); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	bad := BaseSepoliaUSDCDomain()
	bad.Name = ""
	if _, err := NewRPCDomainReader(usdcRPC("USDC"), 0).ReadDomain(t.Context(), bad); !errors.Is(err, ErrInvalidDomain) {
		t.Errorf("invalid expected domain: err = %v", err)
	}
}

func TestRPCDomainReaderRejectsMismatch(t *testing.T) {
	mainnetName := usdcRPC("USD Coin")
	otherVersion := usdcRPC("USDC")
	otherVersion.returns["0x54fd4d50"] = encodeString("1")
	mainnetChain := usdcRPC("USDC")
	mainnetChain.chainID = 8453
	longName := usdcRPC(strings.Repeat("A", 10_000))
	cases := map[string]*fakeRPC{
		"name USD Coin": mainnetName, "version 1": otherVersion, "chain 8453": mainnetChain,
		"empty name": usdcRPC(""), "huge name": longName,
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := NewCachedDomainReader(NewRPCDomainReader(c, 0))
			for range 2 { // a mismatch is never cached: the second read hits the node again
				_, err := r.ReadDomain(t.Context(), BaseSepoliaUSDCDomain())
				if !errors.Is(err, ErrDomainMismatch) {
					t.Fatalf("err = %v, want ErrDomainMismatch", err)
				}
				if len(err.Error()) > 400 {
					t.Fatalf("error message not capped: %d bytes", len(err.Error()))
				}
			}
			if c.calls != 6 {
				t.Fatalf("RPC calls = %d, want 6 (mismatch must not be cached)", c.calls)
			}
		})
	}
}

func TestCachedDomainReaderReadsOnce(t *testing.T) {
	want := BaseSepoliaUSDCDomain()
	c := usdcRPC("USDC")
	c.err = errors.New("rpc down")
	r := NewCachedDomainReader(NewRPCDomainReader(c, 0))
	if _, err := r.ReadDomain(t.Context(), want); err == nil {
		t.Fatal("want error while rpc is down")
	}
	c.err = nil
	for range 3 {
		if _, err := r.ReadDomain(t.Context(), want); err != nil {
			t.Fatal(err)
		}
	}
	// 1 failed call (not cached) + eth_chainId, name() and version() once.
	if c.calls != 4 {
		t.Fatalf("RPC calls = %d, want 4", c.calls)
	}
}
