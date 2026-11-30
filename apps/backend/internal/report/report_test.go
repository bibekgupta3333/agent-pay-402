package report

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

type memoryRepository struct {
	snapshot Snapshot
	start    time.Time
	end      time.Time
	saved    []Result
}

func (m *memoryRepository) Load(_ context.Context, start, end time.Time) (Snapshot, error) {
	m.start, m.end = start, end
	return m.snapshot, nil
}

func (m *memoryRepository) Save(_ context.Context, result Result) (string, error) {
	m.saved = append(m.saved, result)
	return "saved-run", nil
}

type handlerTransport struct{ http.Handler }

func (h handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func newTestChain(t *testing.T, handler http.Handler) *Chain {
	t.Helper()
	client, err := rpc.DialOptions(t.Context(), "http://local.invalid/rpc",
		rpc.WithHTTPClient(&http.Client{Transport: handlerTransport{handler}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return NewChain(client, time.Second)
}

type fixtureChain struct {
	t            *testing.T
	genesis      time.Time
	tip, chainID uint64
	minBlock     uint64
	logs         []chainLog
	logCalls     int
}

func TestRecentReportDoesNotReadAncientHeaders(t *testing.T) {
	genesis := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	fixture := &fixtureChain{t: t, genesis: genesis, tip: 1500, chainID: evm.BaseSepoliaChainID, minBlock: 800}
	chain := newTestChain(t, fixture)
	target := genesis.Add(1000 * 5 * time.Minute)
	block, err := chain.firstAtOrAfter(t.Context(), target, fixture.tip-2)
	if err != nil || block != 1000 {
		t.Fatalf("range start = %d, %v, want 1000", block, err)
	}
}

func (f *fixtureChain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.t.Helper()
	var request struct {
		ID     json.RawMessage
		Method string
		Params []json.RawMessage
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		f.t.Fatal(err)
	}
	var result any
	switch request.Method {
	case "eth_chainId":
		result = hexutil.Uint64(f.chainID)
	case "eth_blockNumber":
		result = hexutil.Uint64(f.tip)
	case "eth_getBlockByNumber":
		var block hexutil.Uint64
		if len(request.Params) != 2 || json.Unmarshal(request.Params[0], &block) != nil ||
			string(request.Params[1]) != "false" || uint64(block) > f.tip-2 || uint64(block) < f.minBlock {
			f.t.Fatalf("unconfirmed or malformed block request: %s", request.Params)
		}
		timestamp := f.genesis.Add(time.Duration(block) * 5 * time.Minute).Unix()
		if timestamp < 0 {
			f.t.Fatalf("fixture produced an invalid timestamp: %d", timestamp)
			return
		}
		result = map[string]hexutil.Uint64{"number": block, "timestamp": hexutil.Uint64(timestamp)}
	case "eth_getLogs":
		var filter struct {
			Address common.Address
			Topics  []common.Hash
			From    hexutil.Uint64 `json:"fromBlock"`
			To      hexutil.Uint64 `json:"toBlock"`
		}
		if len(request.Params) != 1 || json.Unmarshal(request.Params[0], &filter) != nil ||
			filter.Address != usdcAddress || len(filter.Topics) != 1 ||
			filter.From < 2 || filter.To >= 290 || filter.To < filter.From || filter.To-filter.From >= logWindow {
			f.t.Fatalf("log query left the UTC day or provider bounds: %+v", filter)
		}
		f.logCalls++
		logs := []chainLog{}
		for _, log := range f.logs {
			if *log.Block >= filter.From && *log.Block <= filter.To && log.Topics[0] == filter.Topics[0] {
				logs = append(logs, log)
			}
		}
		result = logs
	default:
		f.t.Fatalf("unexpected RPC method %s", request.Method)
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
		f.t.Fatal(err)
	}
}

func fixtureLogs(block uint64, payer, payTo common.Address, nonce, tx common.Hash, amount *big.Int) []chainLog {
	height := hexutil.Uint64(block)
	empty := hexutil.Bytes{}
	word := hexutil.Bytes(amount.FillBytes(make([]byte, 32)))
	return []chainLog{
		{Address: usdcAddress, Topics: []common.Hash{usedTopic, common.BytesToHash(payer[:]), nonce}, Data: &empty, Block: &height, Hash: tx},
		{Address: usdcAddress, Topics: []common.Hash{xferTopic, common.BytesToHash(payer[:]), common.BytesToHash(payTo[:])}, Data: &word, Block: &height, Hash: tx},
	}
}

func TestDailyReportFlagsMismatch(t *testing.T) {
	start := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	payer, recipientA, recipientB, outsider := common.Address{1}, common.Address{2}, common.Address{3}, common.Address{4}
	huge := new(big.Int).Lsh(big.NewInt(1), 200)
	fixture := &fixtureChain{t: t, genesis: start.Add(-10 * time.Minute), tip: 297, chainID: evm.BaseSepoliaChainID}
	fixture.logs = append(fixture.logs, fixtureLogs(1, payer, recipientA, common.Hash{90}, common.Hash{90}, big.NewInt(1))...)
	fixture.logs = append(fixture.logs, fixtureLogs(2, payer, recipientA, common.Hash{11}, common.Hash{21}, big.NewInt(50_000))...)
	fixture.logs = append(fixture.logs, fixtureLogs(202, payer, recipientB, common.Hash{12}, common.Hash{22}, huge)...)
	fixture.logs = append(fixture.logs, fixtureLogs(289, payer, recipientB, common.Hash{14}, common.Hash{24}, big.NewInt(7))...)
	fixture.logs = append(fixture.logs, fixtureLogs(200, outsider, recipientB, common.Hash{91}, common.Hash{91}, big.NewInt(1))...)
	fixture.logs = append(fixture.logs, fixtureLogs(290, payer, recipientB, common.Hash{92}, common.Hash{92}, big.NewInt(1))...)

	repo := &memoryRepository{snapshot: Snapshot{
		Wallets: map[common.Address]bool{payer: true}, PayTos: map[common.Address]bool{recipientA: true, recipientB: true},
		Payments: []SettledPayment{
			{ID: "match", Payer: payer, PayTo: recipientA, Nonce: common.Hash{11}, TxHash: common.Hash{21}, Amount: 50_000},
			{ID: "wrong-details", Payer: payer, PayTo: recipientA, Nonce: common.Hash{12}, TxHash: common.Hash{29}, Amount: 80_000},
			{ID: "missing", Payer: payer, PayTo: recipientB, Nonce: common.Hash{13}, TxHash: common.Hash{23}, Amount: 10},
		},
	}}
	got, err := Run(t.Context(), repo, newTestChain(t, fixture), start.Add(time.Hour).In(time.FixedZone("UTC-7", -7*3600)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Day != "2026-11-28" || got.FromBlock != 2 || got.UntilBlock != 290 || got.ConfirmedBlock != 295 ||
		got.ID != "saved-run" || fixture.logCalls != 4 || !repo.start.Equal(start) || !repo.end.Equal(end) ||
		repo.start.Location() != time.UTC || repo.end.Location() != time.UTC {
		t.Fatalf("wrong UTC day or block range: %+v, filter calls=%d", got, fixture.logCalls)
	}
	wantTotals := []Totals{
		{PayTo: recipientA.Hex(), LedgerPayments: 2, ChainTransfers: 1, LedgerAmount: "130000", ChainAmount: "50000", Delta: "-80000"},
		{PayTo: recipientB.Hex(), LedgerPayments: 1, ChainTransfers: 2, LedgerAmount: "10",
			ChainAmount: new(big.Int).Add(huge, big.NewInt(7)).String(), Delta: new(big.Int).Sub(huge, big.NewInt(3)).String()},
	}
	if !reflect.DeepEqual(got.Totals, wantTotals) {
		t.Fatalf("totals = %+v, want %+v", got.Totals, wantTotals)
	}
	wantKinds := []string{"mismatch_amount", "mismatch_pay_to", "mismatch_tx_hash", "mismatch_missing_ledger", "mismatch_missing_onchain"}
	if len(got.Mismatches) != len(wantKinds) {
		t.Fatalf("differences = %+v", got.Mismatches)
	}
	for i, want := range wantKinds {
		if got.Mismatches[i].Kind != want {
			t.Errorf("difference %d = %+v, want %s", i, got.Mismatches[i], want)
		}
	}
	if got.Mismatches[0].ChainAmount != huge.String() || got.Mismatches[1].ChainPayTo != recipientB.Hex() ||
		got.Mismatches[3].ChainTxHash != (common.Hash{24}).Hex() || got.Mismatches[4].PaymentID != "missing" {
		t.Fatalf("differences lost evidence: %+v", got.Mismatches)
	}
	if len(repo.saved) != 1 || !reflect.DeepEqual(repo.saved[0].Mismatches, got.Mismatches) {
		t.Fatalf("saved = %+v", repo.saved)
	}
}

func TestDailyReportRejectsIncompleteOrWrongChain(t *testing.T) {
	start := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name         string
		tip, chainID uint64
		genesisShift time.Duration
	}{
		{"wrong chain", 297, 1, -10 * time.Minute},
		{"end block still unconfirmed", 291, evm.BaseSepoliaChainID, -10 * time.Minute},
		{"mock history starts after midnight", 297, evm.BaseSepoliaChainID, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &fixtureChain{t: t, genesis: start.Add(tc.genesisShift), tip: tc.tip, chainID: tc.chainID}
			repo := &memoryRepository{}
			if _, err := Run(t.Context(), repo, newTestChain(t, fixture), start); err == nil ||
				len(repo.saved) != 0 || !repo.start.IsZero() || fixture.logCalls != 0 {
				t.Fatalf("incomplete evidence was processed, error=%v loads from=%v saves=%d", err, repo.start, len(repo.saved))
			}
		})
	}
}

func TestDailyReportWithMockFacilitator(t *testing.T) {
	day := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	clk := clock.NewFake(day)
	fac := mockfac.NewFacilitator(clk)
	clk.Advance(time.Hour)
	ready := httpapi.NewReadiness()
	ready.Set(true)
	router := mockfac.NewRouter(mockfac.Deps{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: clk, Ready: ready, Facilitator: fac,
	})
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	payer := crypto.PubkeyToAddress(key.PublicKey)
	recipient := common.Address{2}
	nonce := common.Hash{1}
	auth, err := evm.BuildAuthorization(payer, recipient, 50_000, clk.Now().Add(-time.Minute), clk.Now().Add(time.Minute), nonce)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := evm.TypedDataHash(evm.BaseSepoliaUSDCDomain(), auth)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := evm.SignDigest(digest, key)
	if err != nil {
		t.Fatal(err)
	}
	req := x402.PaymentRequirements{
		Scheme: "exact", Network: x402.NetworkBaseSepolia, Amount: auth.Value,
		Asset: evm.BaseSepoliaUSDC, PayTo: recipient.Hex(), MaxTimeoutSeconds: 120,
		Extra: x402.Extra{Name: evm.BaseSepoliaUSDCName, Version: evm.BaseSepoliaUSDCVersion},
	}
	settled := fac.Settle(mockfac.Request{
		X402Version: x402.Version, PaymentRequirements: req,
		PaymentPayload: x402.PaymentPayload{X402Version: x402.Version, Accepted: req,
			Payload: x402.ExactPayload{Signature: hexutil.Encode(signature), Authorization: x402.Authorization{
				From: payer.Hex(), To: recipient.Hex(), Value: auth.Value, Nonce: nonce.Hex(),
				ValidAfter: x402.Timestamp(auth.ValidAfter), ValidBefore: x402.Timestamp(auth.ValidBefore),
			}}},
	})
	if !settled.Success {
		t.Fatalf("mock settlement = %+v", settled)
	}
	clk.Set(day.AddDate(0, 0, 1).Add(2 * time.Second))
	repo := &memoryRepository{snapshot: Snapshot{
		Wallets: map[common.Address]bool{payer: true}, PayTos: map[common.Address]bool{recipient: true},
		Payments: []SettledPayment{{ID: "local", Payer: payer, PayTo: recipient, Nonce: nonce,
			TxHash: common.HexToHash(settled.Transaction), Amount: auth.Value}},
	}}
	got, err := Run(t.Context(), repo, newTestChain(t, router), day)
	if err != nil || len(got.Mismatches) != 0 || len(got.Totals) != 1 ||
		got.Totals[0].ChainTransfers != 1 || got.Totals[0].ChainAmount != "50000" || got.Totals[0].Delta != "0" ||
		len(repo.saved) != 1 {
		t.Fatalf("mock report = %+v, error = %v", got, err)
	}
}

func TestDailyReportDoesNotPersistRemovedEvidence(t *testing.T) {
	start := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	payer, recipient := common.Address{1}, common.Address{2}
	fixture := &fixtureChain{t: t, genesis: start.Add(-10 * time.Minute), tip: 297, chainID: evm.BaseSepoliaChainID}
	fixture.logs = fixtureLogs(2, payer, recipient, common.Hash{1}, common.Hash{2}, big.NewInt(10))
	fixture.logs[1].Removed = true
	repo := &memoryRepository{snapshot: Snapshot{Wallets: map[common.Address]bool{payer: true}}}
	if _, err := Run(t.Context(), repo, newTestChain(t, fixture), start); err == nil || len(repo.saved) != 0 {
		t.Fatalf("removed evidence was accepted: error=%v saves=%d", err, len(repo.saved))
	}
}
