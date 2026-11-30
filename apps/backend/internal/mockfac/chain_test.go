package mockfac_test

import (
	"fmt"
	"math/big"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

func TestRPCConfirmedChainEvidence(t *testing.T) {
	router, fac, clk := newTestRouter(t)
	server := httptest.NewServer(router)
	defer server.Close()
	client, err := rpc.DialHTTP(server.URL + "/rpc")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	call := func(out any, method string, args ...any) {
		t.Helper()
		if err := client.CallContext(t.Context(), out, method, args...); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}

	var tip hexutil.Uint64
	call(&tip, "eth_blockNumber")
	if tip != 2 {
		t.Fatalf("initial tip = %d, want 2", tip)
	}
	minedBlock := tip
	type blockHeader struct {
		Number    hexutil.Uint64
		Timestamp hexutil.Uint64
	}
	var block *blockHeader
	call(&block, "eth_getBlockByNumber", minedBlock, false)
	if block == nil || block.Number != minedBlock || block.Timestamp.String() != fmt.Sprintf("0x%x", testNow.Unix()) {
		t.Fatalf("initial tip header = %+v", block)
	}
	call(&block, "eth_getBlockByNumber", tip+1, false)
	if block != nil {
		t.Fatalf("future block = %+v, want null", block)
	}

	key := testKey(t)
	request := signedRequest(t, key, 71, nil)
	auth := request.PaymentPayload.Payload.Authorization
	payer := crypto.PubkeyToAddress(key.PublicKey)
	nonce := common.HexToHash(auth.Nonce)
	settled := fac.Settle(request)
	hash := common.HexToHash(settled.Transaction)
	if !settled.Success || hash != mockfac.TxHash(payer, nonce) {
		t.Fatalf("settlement = %+v", settled)
	}
	if again := fac.Settle(request); again.Success {
		t.Fatalf("duplicate was settled: %+v", again)
	}

	stateCall := authStateCall(x402.USDCBaseSepolia, payer, auth.Nonce)["params"].([]any)[0]
	var state hexutil.Bytes
	call(&state, "eth_call", stateCall, minedBlock-1)
	if len(state) != 32 || state[31] != 0 {
		t.Fatalf("state before settlement block = %x", state)
	}
	call(&state, "eth_call", stateCall, "latest")
	if len(state) != 32 || state[31] != 1 {
		t.Fatalf("latest state = %x", state)
	}

	clk.Advance(2 * time.Second)
	call(&tip, "eth_blockNumber")
	call(&block, "eth_getBlockByNumber", tip-2, false)
	if block == nil || block.Number != minedBlock || block.Timestamp.String() != fmt.Sprintf("0x%x", testNow.Unix()) {
		t.Fatalf("confirmed settlement block = %+v", block)
	}
	call(&state, "eth_call", stateCall, block.Number)
	if len(state) != 32 || state[31] != 1 {
		t.Fatalf("confirmed state = %x", state)
	}

	type chainLog struct {
		Address     common.Address
		Topics      []common.Hash
		Data        hexutil.Bytes
		BlockNumber hexutil.Uint64
		TxHash      common.Hash `json:"transactionHash"`
		Removed     bool
	}
	usdc := common.HexToAddress(x402.USDCBaseSepolia)
	payerTopic := common.BytesToHash(payer.Bytes())
	authTopics := []common.Hash{crypto.Keccak256Hash([]byte("AuthorizationUsed(address,bytes32)")), payerTopic, nonce}
	filter := map[string]any{"address": usdc, "topics": authTopics, "fromBlock": minedBlock, "toBlock": block.Number}
	var logs []chainLog
	call(&logs, "eth_getLogs", filter)
	if len(logs) != 1 || !slices.Equal(logs[0].Topics, authTopics) || logs[0].TxHash != hash ||
		logs[0].BlockNumber != minedBlock || logs[0].Address != usdc || len(logs[0].Data) != 0 || logs[0].Removed {
		t.Fatalf("authorization logs = %+v", logs)
	}
	filter["fromBlock"], filter["toBlock"] = minedBlock-1, minedBlock-1
	call(&logs, "eth_getLogs", filter)
	if logs == nil || len(logs) != 0 {
		t.Fatalf("pre-settlement log search = %+v, want []", logs)
	}
	filter["fromBlock"], filter["toBlock"] = minedBlock, minedBlock
	filter["topics"] = []common.Hash{authTopics[0], {}, nonce}
	call(&logs, "eth_getLogs", filter)
	if logs == nil || len(logs) != 0 {
		t.Fatalf("different payer log search = %+v, want []", logs)
	}

	var receipt *struct {
		TxHash      common.Hash `json:"transactionHash"`
		Status      hexutil.Uint64
		BlockNumber hexutil.Uint64
		Logs        []chainLog
	}
	call(&receipt, "eth_getTransactionReceipt", hash)
	if receipt == nil || receipt.TxHash != hash || receipt.Status != 1 ||
		receipt.BlockNumber != minedBlock || len(receipt.Logs) != 2 || !slices.Equal(receipt.Logs[0].Topics, authTopics) {
		t.Fatalf("receipt = %+v", receipt)
	}
	transfer := receipt.Logs[1]
	transferTopics := []common.Hash{
		crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)")), payerTopic,
		common.BytesToHash(common.HexToAddress(auth.To).Bytes()),
	}
	if transfer.TxHash != hash || transfer.Address != usdc || transfer.BlockNumber != minedBlock ||
		!slices.Equal(transfer.Topics, transferTopics) || len(transfer.Data) != 32 ||
		new(big.Int).SetBytes(transfer.Data).Cmp(big.NewInt(int64(auth.Value))) != 0 {
		t.Fatalf("receipt transfer = %+v", transfer)
	}
	call(&receipt, "eth_getTransactionReceipt", common.Hash{})
	if receipt != nil {
		t.Fatalf("unknown receipt = %+v, want null", receipt)
	}

	clk.Advance(time.Minute)
	call(&tip, "eth_blockNumber")
	call(&block, "eth_getBlockByNumber", tip-2, false)
	if block == nil || block.Timestamp.String() != fmt.Sprintf("0x%x", testNow.Add(time.Minute).Unix()) {
		t.Fatalf("confirmed header after expiry = %+v", block)
	}
}
