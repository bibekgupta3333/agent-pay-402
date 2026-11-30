package reconcile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
)

// AuthorizationReader reads the Base Sepolia USDC EIP-3009 nonce state.
// A nil block selects latest. True means the nonce was used or canceled.
type AuthorizationReader interface {
	AuthorizationState(ctx context.Context, payer common.Address, nonce [32]byte, block *uint64) (bool, error)
}

var (
	usdcAddress                  = common.HexToAddress(evm.BaseSepoliaUSDC)
	authorizationStateSelector   = crypto.Keccak256([]byte("authorizationState(address,bytes32)"))[:4]
	errInvalidAuthorizationState = errors.New("authorizationState returned an invalid ABI boolean")
)

// RPCReader reads Base Sepolia USDC through go-ethereum RPC.
type RPCReader struct {
	rpc     evm.RPCCaller
	timeout time.Duration
}

var _ AuthorizationReader = (*RPCReader)(nil)

// NewRPCReader uses the supplied Base Sepolia RPC client. The caller owns the client.
// The timeout bounds each read or lookup. A non-positive value uses evm.DefaultRPCTimeout.
func NewRPCReader(client evm.RPCCaller, timeout time.Duration) *RPCReader {
	if timeout <= 0 {
		timeout = evm.DefaultRPCTimeout
	}
	return &RPCReader{rpc: client, timeout: timeout}
}

// AuthorizationState reads authorizationState(address,bytes32) at the requested block.
func (r *RPCReader) AuthorizationState(ctx context.Context, payer common.Address, nonce [32]byte, block *uint64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	blockArg := "latest"
	if block != nil {
		blockArg = hexutil.EncodeUint64(*block)
	}
	args := struct {
		To   common.Address `json:"to"`
		Data hexutil.Bytes  `json:"data"`
	}{To: usdcAddress, Data: make([]byte, 4+2*common.HashLength)}
	copy(args.Data[:4], authorizationStateSelector)
	copy(args.Data[4+common.HashLength-common.AddressLength:4+common.HashLength], payer[:])
	copy(args.Data[4+common.HashLength:], nonce[:])

	var result hexutil.Bytes
	if err := r.rpc.CallContext(ctx, &result, "eth_call", args, blockArg); err != nil {
		return false, fmt.Errorf("read USDC authorization state at %s: %w", blockArg, err)
	}
	if len(result) != common.HashLength {
		return false, errInvalidAuthorizationState
	}
	switch common.Hash(result) {
	case common.Hash{}:
		return false, nil
	case common.Hash{31: 1}:
		return true, nil
	default:
		return false, errInvalidAuthorizationState
	}
}
