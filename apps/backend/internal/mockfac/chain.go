package mockfac

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// The mock starts with two empty blocks after genesis. One new block per clock
// second lets callers wait for confirmations or expiry without mining a payment.
const initialTip = 2

var (
	authorizationUsedTopic = crypto.Keccak256Hash([]byte("AuthorizationUsed(address,bytes32)"))
	transferTopic          = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))
	usdcAddress            = common.HexToAddress(evm.BaseSepoliaUSDC)
)

type chainSettlement struct {
	auth   authKey
	hash   common.Hash
	block  uint64
	payTo  common.Address
	amount money.Amount
}

// advanceTip is called with f.mu held. Reading with a clock that moved backward
// cannot make previously mined blocks disappear.
func (f *Facilitator) advanceTip(now time.Time) uint64 {
	elapsed := now.Unix() - f.genesis
	if elapsed > 0 {
		f.tip = max(f.tip, uint64(elapsed))
	}
	return f.tip
}

func (f *Facilitator) chainTip() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.advanceTip(f.clock.Now())
}

func (f *Facilitator) authorizationStateAt(key authKey, block uint64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	index, ok := f.used[key]
	return ok && f.settlements[index].block <= block
}

type blockResult struct {
	Number    hexutil.Uint64 `json:"number"`
	Timestamp hexutil.Uint64 `json:"timestamp"`
}

type logResult struct {
	Address     common.Address `json:"address"`
	Topics      []common.Hash  `json:"topics"`
	Data        hexutil.Bytes  `json:"data"`
	BlockNumber hexutil.Uint64 `json:"blockNumber"`
	TxHash      common.Hash    `json:"transactionHash"`
	Removed     bool           `json:"removed"`
}

func (s chainSettlement) logs() [2]logResult {
	payer := common.BytesToHash(s.auth.payer[:])
	value := common.BigToHash(big.NewInt(int64(s.amount)))
	return [2]logResult{
		{
			Address: usdcAddress, Topics: []common.Hash{authorizationUsedTopic, payer, s.auth.nonce},
			Data: hexutil.Bytes{}, BlockNumber: hexutil.Uint64(s.block), TxHash: s.hash,
		},
		{
			Address: usdcAddress, Topics: []common.Hash{transferTopic, payer, common.BytesToHash(s.payTo[:])},
			Data: value[:], BlockNumber: hexutil.Uint64(s.block), TxHash: s.hash,
		},
	}
}

type receiptResult struct {
	TxHash      common.Hash    `json:"transactionHash"`
	Status      hexutil.Uint64 `json:"status"`
	BlockNumber hexutil.Uint64 `json:"blockNumber"`
	Logs        [2]logResult   `json:"logs"`
}

func (f *Facilitator) receipt(hash common.Hash) *receiptResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	index, ok := f.byHash[hash]
	if !ok {
		return nil
	}
	s := f.settlements[index]
	return &receiptResult{TxHash: s.hash, Status: 1, BlockNumber: hexutil.Uint64(s.block), Logs: s.logs()}
}

func (h *handler) ethGetReceipt(params []json.RawMessage) (any, *rpcError) {
	var hash *common.Hash
	if len(params) != 1 || json.Unmarshal(params[0], &hash) != nil || hash == nil {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_getTransactionReceipt needs a transaction hash"}
	}
	// A typed nil pointer encodes as a JSON-RPC null result for an unknown hash.
	return h.fac.receipt(*hash), nil
}

func decodeBlock(raw json.RawMessage, latest uint64) (uint64, error) {
	var tag string
	if err := json.Unmarshal(raw, &tag); err != nil {
		return 0, err
	}
	switch tag {
	case "latest":
		return latest, nil
	case "earliest":
		return 0, nil
	default:
		return hexutil.DecodeUint64(tag)
	}
}

func (h *handler) ethGetBlock(params []json.RawMessage) (any, *rpcError) {
	var full *bool
	if len(params) != 2 || json.Unmarshal(params[1], &full) != nil || full == nil || *full {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_getBlockByNumber needs a block and false"}
	}
	tip := h.fac.chainTip()
	block, err := decodeBlock(params[0], tip)
	if err != nil {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_getBlockByNumber: " + err.Error()}
	}
	if block > tip || block > math.MaxInt64 {
		return (*blockResult)(nil), nil
	}
	return blockResult{
		Number:    hexutil.Uint64(block),
		Timestamp: hexutil.Uint64(max(0, h.fac.genesis+int64(block))),
	}, nil
}

type logFilter struct {
	Address   *common.Address `json:"address"`
	Topics    []*common.Hash  `json:"topics"`
	FromBlock json.RawMessage `json:"fromBlock"`
	ToBlock   json.RawMessage `json:"toBlock"`
}

func (f logFilter) bounds(tip uint64) (from, to uint64, err error) {
	from, to = tip, tip
	if len(f.FromBlock) != 0 {
		from, err = decodeBlock(f.FromBlock, tip)
		if err != nil {
			return 0, 0, err
		}
	}
	if len(f.ToBlock) != 0 {
		to, err = decodeBlock(f.ToBlock, tip)
		if err != nil {
			return 0, 0, err
		}
	}
	if from > to {
		return 0, 0, errors.New("fromBlock exceeds toBlock")
	}
	return from, to, nil
}

func (f logFilter) matches(log logResult) bool {
	if len(f.Topics) > len(log.Topics) {
		return false
	}
	for i, topic := range f.Topics {
		if topic != nil && *topic != log.Topics[i] {
			return false
		}
	}
	return true
}

func (h *handler) ethGetLogs(params []json.RawMessage) (any, *rpcError) {
	var filter *logFilter
	if len(params) != 1 || json.Unmarshal(params[0], &filter) != nil || filter == nil || len(filter.Topics) > 4 {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_getLogs needs a filter with up to four topics"}
	}

	f := h.fac
	f.mu.Lock()
	defer f.mu.Unlock()
	from, to, err := filter.bounds(f.advanceTip(f.clock.Now()))
	if err != nil {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_getLogs: " + err.Error()}
	}

	logs := make([]logResult, 0)
	if filter.Address != nil && *filter.Address != usdcAddress {
		return logs, nil
	}
	for _, settlement := range f.settlements {
		if settlement.block > to {
			break
		}
		if settlement.block < from {
			continue
		}
		for _, log := range settlement.logs() {
			if filter.matches(log) {
				logs = append(logs, log)
			}
		}
	}
	return logs, nil
}
