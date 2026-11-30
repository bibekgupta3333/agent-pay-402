package reconcile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
)

const confirmationDepth = 2

var (
	errNoConfirmedBlock = errors.New("chain has fewer than two blocks beyond genesis")
	errInvalidBlock     = errors.New("RPC did not return the requested block number and timestamp")
)

// Block is the chain snapshot used to check one batch of UNKNOWN payments.
type Block struct {
	Number    uint64
	Timestamp time.Time
}

// ConfirmedBlock reads the header two blocks behind the reported chain tip.
func (r *RPCReader) ConfirmedBlock(ctx context.Context) (Block, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	var chainID hexutil.Uint64
	if err := r.rpc.CallContext(ctx, &chainID, "eth_chainId"); err != nil {
		return Block{}, fmt.Errorf("read chain ID: %w", err)
	}
	if uint64(chainID) != evm.BaseSepoliaChainID {
		return Block{}, fmt.Errorf("unexpected chain ID %d, want %d", chainID, evm.BaseSepoliaChainID)
	}
	var tip *hexutil.Uint64
	if err := r.rpc.CallContext(ctx, &tip, "eth_blockNumber"); err != nil {
		return Block{}, fmt.Errorf("read chain tip: %w", err)
	}
	if tip == nil {
		return Block{}, errInvalidBlock
	}
	if *tip < confirmationDepth {
		return Block{}, errNoConfirmedBlock
	}
	number := *tip - confirmationDepth
	var header *struct {
		Number    *hexutil.Uint64 `json:"number"`
		Timestamp *hexutil.Uint64 `json:"timestamp"`
	}
	if err := r.rpc.CallContext(ctx, &header, "eth_getBlockByNumber", number, false); err != nil {
		return Block{}, fmt.Errorf("read confirmed block %d: %w", number, err)
	}
	if header == nil || header.Number == nil || *header.Number != number ||
		header.Timestamp == nil || *header.Timestamp > math.MaxInt64 {
		return Block{}, errInvalidBlock
	}
	return Block{Number: uint64(number), Timestamp: time.Unix(int64(*header.Timestamp), 0).UTC()}, nil
}
