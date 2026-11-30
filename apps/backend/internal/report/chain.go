package report

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
)

// Keep each getLogs request within the Base Sepolia RPC block range limit.
const logWindow = 200

var (
	usdcAddress = common.HexToAddress(evm.BaseSepoliaUSDC)
	usedTopic   = crypto.Keccak256Hash([]byte("AuthorizationUsed(address,bytes32)"))
	xferTopic   = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))
)

// BlockRange is a half-open range of confirmed blocks.
type BlockRange struct {
	From, Until uint64
}

// Chain reads historical evidence from a verified Base Sepolia RPC endpoint.
type Chain struct {
	rpc       evm.RPCCaller
	confirmed *reconcile.RPCReader
	timeout   time.Duration
}

func NewChain(rpc evm.RPCCaller, timeout time.Duration) *Chain {
	if timeout <= 0 {
		timeout = evm.DefaultRPCTimeout
	}
	return &Chain{rpc: rpc, confirmed: reconcile.NewRPCReader(rpc, timeout), timeout: timeout}
}

func (c *Chain) call(ctx context.Context, result any, method string, args ...any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.rpc.CallContext(ctx, result, method, args...)
}

func (c *Chain) dayRange(ctx context.Context, start, end time.Time) (reconcile.Block, BlockRange, error) {
	head, err := c.confirmed.ConfirmedBlock(ctx)
	if err != nil {
		return reconcile.Block{}, BlockRange{}, err
	}
	if head.Timestamp.Before(end) {
		return reconcile.Block{}, BlockRange{}, fmt.Errorf("confirmed block time %s precedes the end of the report day", head.Timestamp)
	}
	from, err := c.firstAtOrAfter(ctx, start, head.Number)
	if err != nil {
		return reconcile.Block{}, BlockRange{}, err
	}
	if from == 0 {
		genesis, err := c.blockTime(ctx, 0)
		if err != nil {
			return reconcile.Block{}, BlockRange{}, err
		}
		if genesis.After(start) {
			return reconcile.Block{}, BlockRange{}, fmt.Errorf("chain history starts at %s, after the start of the report day", genesis)
		}
	}
	until, err := c.firstAtOrAfter(ctx, end, head.Number)
	if err != nil {
		return reconcile.Block{}, BlockRange{}, err
	}
	if from > until {
		return reconcile.Block{}, BlockRange{}, errors.New("inconsistent day block boundaries")
	}
	return head, BlockRange{from, until}, nil
}

// firstAtOrAfter brackets recent days from a confirmed head before doing a binary search.
// This avoids asking a non-archive provider for ancient headers to report a recent day.
// The caller has verified that the head timestamp is at or after the target.
func (c *Chain) firstAtOrAfter(ctx context.Context, target time.Time, high uint64) (uint64, error) {
	low := high
	for step := uint64(1); low > 0; step *= 2 {
		low -= min(low, step)
		timestamp, err := c.blockTime(ctx, low)
		if err != nil {
			return 0, err
		}
		if timestamp.Before(target) {
			low++
			break
		}
		high = low
	}
	for low < high {
		mid := low + (high-low)/2
		timestamp, err := c.blockTime(ctx, mid)
		if err != nil {
			return 0, err
		}
		if timestamp.Before(target) {
			low = mid + 1
		} else {
			high = mid
		}
	}
	return low, nil
}

func (c *Chain) blockTime(ctx context.Context, block uint64) (time.Time, error) {
	var header *struct {
		Number    *hexutil.Uint64 `json:"number"`
		Timestamp *hexutil.Uint64 `json:"timestamp"`
	}
	if err := c.call(ctx, &header, "eth_getBlockByNumber", hexutil.Uint64(block), false); err != nil {
		return time.Time{}, fmt.Errorf("read block %d: %w", block, err)
	}
	if header == nil || header.Number == nil || uint64(*header.Number) != block ||
		header.Timestamp == nil || *header.Timestamp > math.MaxInt64 {
		return time.Time{}, fmt.Errorf("invalid header for block %d", block)
	}
	return time.Unix(int64(*header.Timestamp), 0).UTC(), nil
}

type chainLog struct {
	Address common.Address  `json:"address"`
	Topics  []common.Hash   `json:"topics"`
	Data    *hexutil.Bytes  `json:"data"`
	Block   *hexutil.Uint64 `json:"blockNumber"`
	Hash    common.Hash     `json:"transactionHash"`
	Removed bool            `json:"removed"`
}

type transaction struct {
	hash  common.Hash
	payer common.Address
}

type chainTransfer struct {
	tx     transaction
	payTo  common.Address
	nonce  *common.Hash
	amount *big.Int
}

func (c *Chain) transfers(ctx context.Context, blocks BlockRange, snapshot Snapshot) ([]chainTransfer, error) {
	if len(snapshot.Wallets) == 0 {
		return nil, nil
	}
	type evidence struct {
		block     uint64
		nonces    []common.Hash
		transfers []chainTransfer
	}
	byTransaction := make(map[transaction]*evidence)
	for _, topic := range []common.Hash{usedTopic, xferTopic} {
		err := c.readLogs(ctx, blocks, topic, func(log chainLog, payer common.Address) error {
			if !snapshot.Wallets[payer] {
				return nil
			}
			tx := transaction{hash: log.Hash, payer: payer}
			e := byTransaction[tx]
			if e == nil {
				e = &evidence{block: uint64(*log.Block)}
				byTransaction[tx] = e
			} else if e.block != uint64(*log.Block) {
				return fmt.Errorf("inconsistent block for transaction %s", log.Hash)
			}
			if topic == usedTopic {
				e.nonces = append(e.nonces, log.Topics[2])
			} else {
				payTo, err := topicAddress(log.Topics[2])
				if err != nil {
					return err
				}
				e.transfers = append(e.transfers, chainTransfer{tx: tx, payTo: payTo, amount: new(big.Int).SetBytes(*log.Data)})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	var transfers []chainTransfer
	for tx, e := range byTransaction {
		if len(e.nonces) == 0 {
			// Only tracked destinations matter for ordinary ERC-20 transfers.
			for _, transfer := range e.transfers {
				if snapshot.PayTos[transfer.payTo] {
					transfers = append(transfers, transfer)
				}
			}
			continue
		}
		// A transaction with several transfers or nonces from this payer has
		// ambiguous pairing. Fail the report instead of assigning money to a guess.
		if len(e.nonces) != 1 || len(e.transfers) != 1 {
			return nil, fmt.Errorf("ambiguous USDC authorization and transfer evidence for %s from %s", tx.hash, tx.payer)
		}
		transfer := e.transfers[0]
		transfer.nonce = &e.nonces[0]
		transfers = append(transfers, transfer)
	}
	return transfers, nil
}

func (c *Chain) readLogs(ctx context.Context, blocks BlockRange, topic common.Hash, visit func(chainLog, common.Address) error) error {
	for from := blocks.From; from < blocks.Until; {
		next := from + min(logWindow, blocks.Until-from)
		filter := struct {
			Address common.Address `json:"address"`
			Topics  []common.Hash  `json:"topics"`
			From    hexutil.Uint64 `json:"fromBlock"`
			To      hexutil.Uint64 `json:"toBlock"`
		}{usdcAddress, []common.Hash{topic}, hexutil.Uint64(from), hexutil.Uint64(next - 1)}
		var logs []chainLog
		if err := c.call(ctx, &logs, "eth_getLogs", filter); err != nil {
			return fmt.Errorf("read USDC logs in blocks %d–%d: %w", from, next-1, err)
		}
		if logs == nil {
			return errors.New("eth_getLogs returned null")
		}
		for _, log := range logs {
			if log.Removed || log.Address != usdcAddress || log.Hash == (common.Hash{}) || log.Block == nil ||
				uint64(*log.Block) < from || uint64(*log.Block) >= next ||
				len(log.Topics) != 3 || log.Topics[0] != topic || log.Data == nil ||
				(topic == usedTopic && len(*log.Data) != 0) || (topic == xferTopic && len(*log.Data) != common.HashLength) {
				return errors.New("invalid USDC log in confirmed range")
			}
			payer, err := topicAddress(log.Topics[1])
			if err != nil {
				return err
			}
			if err := visit(log, payer); err != nil {
				return err
			}
		}
		from = next
	}
	return nil
}

func topicAddress(topic common.Hash) (common.Address, error) {
	if common.BytesToHash(topic[12:]) != topic {
		return common.Address{}, errors.New("invalid address topic in USDC log")
	}
	return common.BytesToAddress(topic[12:]), nil
}
