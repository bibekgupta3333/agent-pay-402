package reconcile_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
)

const (
	usdcHex       = "0x036cbd53842c5426634e7929541ec2318f3dcf7e"
	payerHex      = "0x857b06519e91e3a54538791bdbb0e22373e36b66"
	nonceHex      = "0xf3746613c2d920b5fdabc0856f2aeb2d4f88ee6037b8cc5d04a71a4462f13480"
	payerTopic    = "0x000000000000000000000000857b06519e91e3a54538791bdbb0e22373e36b66"
	usedTopic     = "0x98de503528ee59b575ef0c0a2576a82497bfc029a5685b209e9ec333479b10a5"
	logPayerTopic = "0x0000000000000000000000000f1e5f444e54cf6fc4171b5d7cbf37a1d78672e0"
	logNonceHex   = "0xa56786c9f3b244cc85a83774685060c600000000000000000000000000000000"
	logBlock      = 0x3e6132e
)

var (
	payer    = common.HexToAddress(payerHex)
	nonce    = common.HexToHash(nonceHex)
	logPayer = common.HexToAddress("0x0f1e5f444e54cf6fc4171b5d7cbf37a1d78672e0")
	logNonce = common.HexToHash(logNonceHex)
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func newReader(t *testing.T, handler http.Handler) *reconcile.RPCReader {
	t.Helper()
	httpClient := &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		defer func() { _ = req.Body.Close() }()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Result(), nil
	})}
	client, err := rpc.DialOptions(t.Context(), "http://fixture.invalid/rpc", rpc.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return reconcile.NewRPCReader(client, time.Second)
}

type exchange struct {
	method   string
	params   string
	response string // JSON-RPC response members excluding id and jsonrpc
}

func replay(t *testing.T, exchanges ...exchange) *reconcile.RPCReader {
	t.Helper()
	next := 0
	t.Cleanup(func() {
		if next != len(exchanges) {
			t.Errorf("played %d of %d RPC exchanges", next, len(exchanges))
		}
	})
	return newReader(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var call struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil || next >= len(exchanges) {
			t.Errorf("unexpected RPC %s: %v", call.Method, err)
			http.Error(w, "unexpected RPC", http.StatusBadRequest)
			return
		}
		want := exchanges[next]
		next++
		if len(call.Params) == 0 {
			call.Params = json.RawMessage("[]")
		}
		var gotParams, wantParams any
		gotErr := json.Unmarshal(call.Params, &gotParams)
		wantErr := json.Unmarshal([]byte(want.params), &wantParams)
		if call.Method != want.method || gotErr != nil || wantErr != nil || !reflect.DeepEqual(gotParams, wantParams) {
			t.Errorf("RPC %s %s, want %s %s", call.Method, call.Params, want.method, want.params)
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%s}`, call.ID, want.response); err != nil {
			t.Error(err)
		}
	}))
}

func TestAuthorizationStateRPC(t *testing.T) {
	// Captured via eth_call on https://sepolia.base.org for the x402 example in docs/x402-protocol.md.
	raw, err := os.ReadFile("testdata/authorization_state.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		Result json.RawMessage
	}
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	block := uint64(123)
	zeroWord := strings.Repeat("00", 32)
	for _, tc := range []struct {
		name, result, blockArg string
		at                     *uint64
		used, wantErr          bool
	}{
		{name: "used or canceled", result: `"result":` + string(recorded.Result), blockArg: "latest", used: true},
		{name: "unused at a specific block", result: `"result":"0x` + zeroWord + `"`, blockArg: "0x7b", at: &block},
		{name: "dirty boolean", result: `"result":"0x01` + zeroWord[2:62] + `01"`, blockArg: "latest", wantErr: true},
		{name: "invalid boolean", result: `"result":"0x` + zeroWord[:62] + `02"`, blockArg: "latest", wantErr: true},
		{name: "short word", result: `"result":"0x01"`, blockArg: "latest", wantErr: true},
		{name: "extra word", result: `"result":"0x` + zeroWord + zeroWord + `"`, blockArg: "latest", wantErr: true},
		{name: "null", result: `"result":null`, blockArg: "latest", wantErr: true},
		{name: "RPC error", result: rpcError, blockArg: "latest", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := fmt.Sprintf(`[{"to":%q,"data":"0xe94a0102%s%s"},%q]`, usdcHex, payerTopic[2:], nonceHex[2:], tc.blockArg)
			var reader reconcile.AuthorizationReader = replay(t, exchange{"eth_call", params, tc.result})
			got, err := reader.AuthorizationState(t.Context(), payer, nonce, tc.at)
			if got != tc.used || (err != nil) != tc.wantErr {
				t.Fatalf("AuthorizationState = %t, %v", got, err)
			}
		})
	}
}

const rpcError = `"error":{"code":-32000,"message":"provider unavailable"}`

func logQuery(from, to uint64, response string) exchange {
	return exchange{"eth_getLogs", fmt.Sprintf(
		`[{"address":%q,"topics":[%q,%q,%q],"fromBlock":"0x%x","toBlock":"0x%x"}]`,
		usdcHex, usedTopic, logPayerTopic, logNonceHex, from, to), response}
}

func logFixture(t *testing.T) (string, common.Hash) {
	t.Helper()
	// Captured via eth_getLogs on https://sepolia.base.org.
	raw, err := os.ReadFile("testdata/authorization_used.json")
	if err != nil {
		t.Fatal(err)
	}
	var log struct{ TransactionHash common.Hash }
	if err := json.Unmarshal(raw, &log); err != nil {
		t.Fatal(err)
	}
	return string(raw), log.TransactionHash
}

func TestFindTxHashFromLog(t *testing.T) {
	log, hash := logFixture(t)
	const from = logBlock - 201
	const second = logBlock - 1
	badLogs := []string{
		strings.Replace(log, `"removed": false`, `"removed": true`, 1),
		strings.Replace(log, usedTopic, "0x"+strings.Repeat("00", 32), 1),
		strings.Replace(log, logPayerTopic, "0x"+strings.Repeat("01", 32), 1),
		strings.Replace(log, logNonceHex, "0x"+strings.Repeat("02", 32), 1),
		strings.Replace(log, usdcHex, "0x"+strings.Repeat("03", 20), 1),
		strings.Replace(log, hash.Hex(), "0x"+strings.Repeat("00", 32), 1),
		strings.Replace(log, fmt.Sprintf("0x%x", logBlock), fmt.Sprintf("0x%x", from), 1),
	}
	r := replay(t,
		logQuery(from, second-1, `"result":[]`),
		logQuery(second, logBlock, `"result":[`+strings.Join(append(badLogs, log), ",")+`]`))
	got, err := r.FindTxHash(t.Context(), logPayer, logNonce, "", from, logBlock)
	if got != hash || err != nil {
		t.Fatalf("FindTxHash = %s, %v, want %s", got, err, hash)
	}
	r = replay(t, logQuery(second, logBlock, `"result":[`+strings.Join(badLogs, ",")+`]`))
	got, err = r.FindAuthorizationUsed(t.Context(), logPayer, logNonce, second, logBlock)
	if got != (common.Hash{}) || err != nil {
		t.Fatalf("nonmatching logs returned %s, %v", got, err)
	}
}

func TestFindTxHashFromStoredReceipt(t *testing.T) {
	log, hash := logFixture(t)
	const block = logBlock
	transfer := fmt.Sprintf(`{"address":%q,"transactionHash":%q,"blockNumber":"0x%x",
		"topics":["0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef",%q,%q],
		"data":"0x%s0001"}`, usdcHex, hash, block, logPayerTopic, logPayerTopic, strings.Repeat("00", 30))
	receipt := fmt.Sprintf(`"result":{"transactionHash":%q,"status":"0x1","blockNumber":"0x%x","logs":[%s,%s]}`, hash, block, log, transfer)
	for _, tc := range []struct {
		name, stored, receipt    string
		fallback, found, wantErr bool
	}{
		{name: "confirmed", stored: hash.Hex(), receipt: receipt, found: true},
		{name: "pending", stored: hash.Hex(), receipt: `"result":null`, fallback: true, found: true},
		{name: "failed", stored: hash.Hex(), receipt: strings.Replace(receipt, `"status":"0x1"`, `"status":"0x0"`, 1), fallback: true},
		{name: "no transfer", stored: hash.Hex(), receipt: fmt.Sprintf(`"result":{"transactionHash":%q,"status":"0x1","blockNumber":"0x%x","logs":[%s]}`, hash, block, log), fallback: true},
		{name: "invalid stored hash", stored: "0x1234", fallback: true, found: true},
		{name: "receipt RPC error, log found", stored: hash.Hex(), receipt: rpcError, fallback: true, found: true},
		{name: "receipt RPC error, no log", stored: hash.Hex(), receipt: rpcError, fallback: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var exchanges []exchange
			if tc.receipt != "" {
				exchanges = append(exchanges, exchange{"eth_getTransactionReceipt", fmt.Sprintf(`[%q]`, hash), tc.receipt})
			}
			if tc.fallback {
				result := `"result":[]`
				if tc.found {
					result = `"result":[` + log + `]`
				}
				exchanges = append(exchanges, logQuery(block, block, result))
			}
			want := common.Hash{}
			if tc.found {
				want = hash
			}
			got, err := replay(t, exchanges...).FindTxHash(t.Context(), logPayer, logNonce, tc.stored, block, block)
			if got != want || (err != nil) != tc.wantErr {
				t.Fatalf("FindTxHash = %s, %v, want %s, error=%t", got, err, want, tc.wantErr)
			}
		})
	}
}

func TestFindAuthorizationUsedRPCError(t *testing.T) {
	r := replay(t, logQuery(0, 199, rpcError))
	hash, err := r.FindAuthorizationUsed(t.Context(), logPayer, logNonce, 0, 200)
	var rpcErr rpc.Error
	if hash != (common.Hash{}) || !errors.As(err, &rpcErr) || rpcErr.ErrorCode() != -32000 {
		t.Fatalf("FindAuthorizationUsed = %s, %v", hash, err)
	}
}

func TestFindAuthorizationUsedBlockRange(t *testing.T) {
	const lastBlock = ^uint64(0)
	r := replay(t, logQuery(lastBlock, lastBlock, `"result":[]`))
	if hash, err := r.FindAuthorizationUsed(t.Context(), logPayer, logNonce, lastBlock, lastBlock); hash != (common.Hash{}) || err != nil {
		t.Fatalf("last block = %s, %v", hash, err)
	}
	r = replay(t)
	if hash, err := r.FindAuthorizationUsed(t.Context(), logPayer, logNonce, lastBlock, lastBlock-1); hash != (common.Hash{}) || err == nil {
		t.Fatalf("inverted range = %s, %v", hash, err)
	}
}

func TestFindSettlementTxWithoutBlockHint(t *testing.T) {
	_, hash := logFixture(t)
	pending := exchange{"eth_getTransactionReceipt", fmt.Sprintf(`[%q]`, hash), `"result":null`}
	for _, hint := range []*uint64{nil, new(uint64(logBlock + 1))} {
		reader := replay(t, pending)
		got, err := reader.FindSettlementTx(t.Context(), logPayer, logNonce, hash.Hex(), hint, logBlock)
		if got != (common.Hash{}) || err != nil {
			t.Fatalf("FindSettlementTx = %s, %v", got, err)
		}
	}
}
