package evm

import (
	"context"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// fakeCaller answers name()/version() by selector and counts calls. No network.
type fakeCaller struct {
	chainID *big.Int
	returns map[string][]byte // selector hex → ABI-encoded return
	err     error
	calls   int
}

func (f *fakeCaller) CallContract(_ context.Context, msg ethereum.CallMsg, _ *big.Int) ([]byte, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out, ok := f.returns[hexutil.Encode(msg.Data)]
	if !ok {
		return nil, errors.New("execution reverted")
	}
	return out, nil
}

func (f *fakeCaller) ChainID(context.Context) (*big.Int, error) { return f.chainID, nil }

func encodeString(t *testing.T, s string) []byte {
	t.Helper()
	ty, err := abi.NewType("string", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := abi.Arguments{{Type: ty}}.Pack(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func usdcCaller(t *testing.T, name string) *fakeCaller {
	t.Helper()
	return &fakeCaller{
		chainID: big.NewInt(84532),
		returns: map[string][]byte{
			"0x06fdde03": encodeString(t, name), // name()
			"0x54fd4d50": encodeString(t, "2"),  // version()
		},
	}
}

func TestRPCDomainReaderReadsBaseSepoliaUSDC(t *testing.T) {
	token := common.HexToAddress(BaseSepoliaUSDC)
	d, err := NewRPCDomainReader(usdcCaller(t, "USDC")).ReadDomain(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	if d != BaseSepoliaUSDCDomain() {
		t.Fatalf("domain = %+v, want %+v", d, BaseSepoliaUSDCDomain())
	}
}

func TestRPCDomainReaderErrors(t *testing.T) {
	token := common.HexToAddress(BaseSepoliaUSDC)
	empty := usdcCaller(t, "")
	garbage := usdcCaller(t, "USDC")
	garbage.returns["0x54fd4d50"] = []byte{1, 2, 3}
	failing := usdcCaller(t, "USDC")
	failing.err = errors.New("rpc down")
	for name, c := range map[string]*fakeCaller{"empty name": empty, "garbage version": garbage, "rpc error": failing} {
		if _, err := NewRPCDomainReader(c).ReadDomain(t.Context(), token); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestCachedDomainReaderReadsOnce(t *testing.T) {
	token := common.HexToAddress(BaseSepoliaUSDC)
	c := usdcCaller(t, "USDC")
	c.err = errors.New("rpc down")
	r := NewCachedDomainReader(NewRPCDomainReader(c))
	if _, err := r.ReadDomain(t.Context(), token); err == nil {
		t.Fatal("want error while rpc is down")
	}
	c.err = nil
	for range 3 {
		if _, err := r.ReadDomain(t.Context(), token); err != nil {
			t.Fatal(err)
		}
	}
	// 1 failed call (not cached) + name() + version() once.
	if c.calls != 3 {
		t.Fatalf("CallContract calls = %d, want 3", c.calls)
	}
}
