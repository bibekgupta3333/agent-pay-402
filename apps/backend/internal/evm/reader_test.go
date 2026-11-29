package evm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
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
	token := common.HexToAddress(BaseSepoliaUSDC)
	d, err := NewRPCDomainReader(usdcRPC("USDC"), 0).ReadDomain(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	if d != BaseSepoliaUSDCDomain() {
		t.Fatalf("domain = %+v, want %+v", d, BaseSepoliaUSDCDomain())
	}
}

func TestRPCDomainReaderErrors(t *testing.T) {
	token := common.HexToAddress(BaseSepoliaUSDC)
	empty := usdcRPC("")
	garbage := usdcRPC("USDC")
	garbage.returns["0x54fd4d50"] = []byte{1, 2, 3}
	failing := usdcRPC("USDC")
	failing.err = errors.New("rpc down")
	for name, c := range map[string]*fakeRPC{"empty name": empty, "garbage version": garbage, "rpc error": failing} {
		if _, err := NewRPCDomainReader(c, 0).ReadDomain(t.Context(), token); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestCachedDomainReaderReadsOnce(t *testing.T) {
	token := common.HexToAddress(BaseSepoliaUSDC)
	c := usdcRPC("USDC")
	c.err = errors.New("rpc down")
	r := NewCachedDomainReader(NewRPCDomainReader(c, 0))
	if _, err := r.ReadDomain(t.Context(), token); err == nil {
		t.Fatal("want error while rpc is down")
	}
	c.err = nil
	for range 3 {
		if _, err := r.ReadDomain(t.Context(), token); err != nil {
			t.Fatal(err)
		}
	}
	// 1 failed call (not cached) + eth_chainId, name() and version() once.
	if c.calls != 4 {
		t.Fatalf("RPC calls = %d, want 4", c.calls)
	}
}
