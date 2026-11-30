package reconcile

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

// The Base Sepolia public RPC caps eth_getLogs at 200 blocks (D-18).
const logWindow = 200

var (
	authorizationUsedTopic = crypto.Keccak256Hash([]byte("AuthorizationUsed(address,bytes32)"))
	transferTopic          = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))
	errInvalidBlockRange   = errors.New("invalid authorization log block range")
	errMissingLogs         = errors.New("eth_getLogs returned null")
)

type chainLog struct {
	Address     common.Address  `json:"address"`
	Topics      []common.Hash   `json:"topics"`
	Data        hexutil.Bytes   `json:"data"`
	BlockNumber *hexutil.Uint64 `json:"blockNumber"`
	TxHash      common.Hash     `json:"transactionHash"`
	Removed     bool            `json:"removed"`
}

func authorizationTopics(payer common.Address, nonce [32]byte) []common.Hash {
	return []common.Hash{authorizationUsedTopic, common.BytesToHash(payer[:]), nonce}
}

func (l chainLog) isUSDCInRange(fromBlock, toBlock uint64) bool {
	return !l.Removed && l.Address == usdcAddress && l.TxHash != (common.Hash{}) &&
		l.BlockNumber != nil && uint64(*l.BlockNumber) >= fromBlock && uint64(*l.BlockNumber) <= toBlock
}

func (l chainLog) matchesAuthorization(topics []common.Hash) bool {
	return len(l.Data) == 0 && slices.Equal(l.Topics, topics)
}

// FindAuthorizationUsed finds a matching USDC event within the inclusive block range.
// A zero hash and nil error mean no matching event was found in that range.
func (r *RPCReader) FindAuthorizationUsed(ctx context.Context, payer common.Address, nonce [32]byte, fromBlock, toBlock uint64) (common.Hash, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return r.findAuthorizationUsed(ctx, authorizationTopics(payer, nonce), fromBlock, toBlock)
}

func (r *RPCReader) findAuthorizationUsed(ctx context.Context, topics []common.Hash, fromBlock, toBlock uint64) (common.Hash, error) {
	if fromBlock > toBlock {
		return common.Hash{}, errInvalidBlockRange
	}

	for {
		end := fromBlock + min(toBlock-fromBlock, logWindow-1)
		filter := struct {
			Address   common.Address `json:"address"`
			Topics    []common.Hash  `json:"topics"`
			FromBlock hexutil.Uint64 `json:"fromBlock"`
			ToBlock   hexutil.Uint64 `json:"toBlock"`
		}{usdcAddress, topics, hexutil.Uint64(fromBlock), hexutil.Uint64(end)}

		var logs []chainLog
		if err := r.rpc.CallContext(ctx, &logs, "eth_getLogs", filter); err != nil {
			return common.Hash{}, fmt.Errorf("read USDC authorization logs in blocks %d–%d: %w", fromBlock, end, err)
		}
		if logs == nil {
			return common.Hash{}, errMissingLogs
		}
		for _, log := range logs {
			if log.isUSDCInRange(fromBlock, end) && log.matchesAuthorization(topics) {
				return log.TxHash, nil
			}
		}
		if end == toBlock {
			return common.Hash{}, nil
		}
		fromBlock = end + 1
	}
}

// FindTxHash checks a stored settle response's transaction hash first, then scans for
// AuthorizationUsed within the inclusive block range. A zero hash and nil error mean neither path found a match.
// Use the same upper block bound as the authorization state read to keep the evidence consistent.
func (r *RPCReader) FindTxHash(ctx context.Context, payer common.Address, nonce [32]byte, storedTx string, fromBlock, toBlock uint64) (common.Hash, error) {
	if fromBlock > toBlock {
		return common.Hash{}, errInvalidBlockRange
	}
	return r.findSettlementTx(ctx, payer, nonce, storedTx, &fromBlock, fromBlock, toBlock)
}

// FindSettlementTx verifies a stored hash and optionally searches for AuthorizationUsed logs.
// A nil hint permits receipt lookup at any block through the confirmed head without scanning chain history.
// The hint bounds only the log search. Receipts have their own block number.
func (r *RPCReader) FindSettlementTx(ctx context.Context, payer common.Address, nonce [32]byte, storedTx string, fromBlock *uint64, toBlock uint64) (common.Hash, error) {
	return r.findSettlementTx(ctx, payer, nonce, storedTx, fromBlock, 0, toBlock)
}

func (r *RPCReader) findSettlementTx(ctx context.Context, payer common.Address, nonce [32]byte, storedTx string, fromBlock *uint64, receiptFrom, toBlock uint64) (common.Hash, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	topics := authorizationTopics(payer, nonce)
	var receiptErr error
	var hash common.Hash
	if hash.UnmarshalText([]byte(storedTx)) == nil && hash != (common.Hash{}) {
		var confirmed bool
		confirmed, receiptErr = r.confirmStoredTx(ctx, hash, topics, receiptFrom, toBlock)
		if confirmed {
			return hash, nil
		}
	}

	if fromBlock == nil || *fromBlock > toBlock {
		return common.Hash{}, receiptErr
	}
	found, err := r.findAuthorizationUsed(ctx, topics, *fromBlock, toBlock)
	if found != (common.Hash{}) {
		return found, nil
	}
	return common.Hash{}, errors.Join(receiptErr, err)
}

func (r *RPCReader) confirmStoredTx(ctx context.Context, hash common.Hash, topics []common.Hash, fromBlock, toBlock uint64) (bool, error) {
	var receipt *struct {
		TxHash      common.Hash     `json:"transactionHash"`
		Status      hexutil.Uint64  `json:"status"`
		BlockNumber *hexutil.Uint64 `json:"blockNumber"`
		Logs        []chainLog      `json:"logs"`
	}
	if err := r.rpc.CallContext(ctx, &receipt, "eth_getTransactionReceipt", hash); err != nil {
		return false, fmt.Errorf("read stored settlement receipt: %w", err)
	}
	if receipt == nil || receipt.Status != 1 || receipt.TxHash != hash || receipt.BlockNumber == nil {
		return false, nil
	}

	block := uint64(*receipt.BlockNumber)
	if block < fromBlock || block > toBlock {
		return false, nil
	}

	var used, transferred bool
	for _, log := range receipt.Logs {
		if log.TxHash != hash || !log.isUSDCInRange(block, block) {
			continue
		}
		used = used || log.matchesAuthorization(topics)
		transferred = transferred || (len(log.Topics) == 3 && log.Topics[0] == transferTopic &&
			log.Topics[1] == topics[1] && len(log.Data) == common.HashLength)
	}
	return used && transferred, nil
}
