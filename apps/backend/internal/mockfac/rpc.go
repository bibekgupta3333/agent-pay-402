package mockfac

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// JSON-RPC 2.0 error codes.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcExecution      = -32000 // geth's generic server error, used for a reverted call
)

// authorizationStateSig is the USDC function the reconciler calls (D-18, x402-protocol.md §4).
const authorizationStateSig = "authorizationState(address,bytes32)"

// ErrUnsupportedCall is returned by DecodeAuthorizationStateCall for calldata that is not authorizationState.
var ErrUnsupportedCall = errors.New("unsupported call")

// AuthorizationStateSelector returns the 4-byte selector of authorizationState(address,bytes32): 0xe94a0102.
func AuthorizationStateSelector() []byte { return crypto.Keccak256([]byte(authorizationStateSig))[:4] }

// DecodeAuthorizationStateCall parses calldata selector ‖ address word ‖ bytes32 word. Pure.
func DecodeAuthorizationStateCall(data []byte) (common.Address, [32]byte, error) {
	if len(data) != 4+64 || !bytes.Equal(data[:4], AuthorizationStateSelector()) {
		return common.Address{}, [32]byte{}, fmt.Errorf("%w: want %s", ErrUnsupportedCall, authorizationStateSig)
	}
	addrWord := data[4:36]
	if !bytes.Equal(addrWord[:12], make([]byte, 12)) {
		return common.Address{}, [32]byte{}, fmt.Errorf("%w: address word has high bytes set", ErrUnsupportedCall)
	}
	var nonce [32]byte
	copy(nonce[:], data[36:68])
	return common.BytesToAddress(addrWord[12:]), nonce, nil
}

// EncodeBool ABI-encodes b as one 32-byte word, as eth_call returns it. Pure.
func EncodeBool(b bool) string {
	w := make([]byte, 32)
	if b {
		w[31] = 1
	}
	return hexutil.Encode(w)
}

type rpcRequest struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      json.RawMessage   `json:"id"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// callArgs is the first eth_call parameter; geth clients send the calldata as "input", older ones as "data".
type callArgs struct {
	To    string        `json:"to"`
	Data  hexutil.Bytes `json:"data"`
	Input hexutil.Bytes `json:"input"`
}

// rpc serves the fake chain view (D-04): a JSON-RPC subset backed by the mock's settlement record, so the
// reconciler (D-18) runs unchanged in mock mode. Every reply is HTTP 200, as Ethereum nodes do; errors are in
// the JSON-RPC body. Batches are not supported.
func (h *handler) rpc(c *gin.Context) {
	var req rpcRequest
	if err := decodeJSON(c, &req, false); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		e := &rpcError{Code: rpcInvalidRequest, Message: "invalid JSON-RPC 2.0 request (batches are not supported)"}
		if isParseError(err) {
			e = &rpcError{Code: rpcParseError, Message: "parse error: " + err.Error()}
		}
		c.JSON(http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: e})
		return
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	if len(resp.ID) == 0 {
		resp.ID = json.RawMessage("null")
	}
	result, rerr := h.dispatch(req)
	if rerr != nil {
		resp.Error = rerr
	} else {
		resp.Result = result
	}
	c.JSON(http.StatusOK, resp)
}

// isParseError reports whether the body was not one JSON value at all (-32700), as opposed to valid JSON of
// the wrong shape, such as a batch array (-32600).
func isParseError(err error) bool {
	var syn *json.SyntaxError
	return errors.As(err, &syn) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, x402.ErrTrailingData)
}

func (h *handler) dispatch(req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "eth_chainId":
		return hexutil.EncodeUint64(evm.BaseSepoliaChainID), nil
	case "eth_call":
		return h.ethCall(req.Params)
	case "eth_blockNumber":
		if len(req.Params) != 0 {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_blockNumber takes no parameters"}
		}
		return hexutil.Uint64(h.fac.chainTip()), nil
	case "eth_getBlockByNumber":
		return h.ethGetBlock(req.Params)
	case "eth_getLogs":
		return h.ethGetLogs(req.Params)
	case "eth_getTransactionReceipt":
		return h.ethGetReceipt(req.Params)
	}
	return nil, &rpcError{Code: rpcMethodNotFound, Message: fmt.Sprintf("method %.64q not supported", req.Method)}
}

// ethCall answers USDC authorizationState(payer, nonce) from the record; any other call is an error, so a
// reconciler bug that calls something else fails loudly instead of reading a made-up answer.
func (h *handler) ethCall(params []json.RawMessage) (any, *rpcError) {
	if len(params) == 0 || len(params) > 2 {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_call needs a call object and optional block"}
	}
	var args callArgs
	if err := json.Unmarshal(params[0], &args); err != nil {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_call: " + err.Error()}
	}
	if !strings.EqualFold(args.To, evm.BaseSepoliaUSDC) {
		return nil, &rpcError{Code: rpcExecution, Message: fmt.Sprintf("execution reverted: the mock only serves USDC %s", evm.BaseSepoliaUSDC)}
	}
	data := args.Input
	switch {
	case len(data) == 0:
		data = args.Data
	case len(args.Data) > 0 && !bytes.Equal(args.Data, args.Input):
		// geth refuses this too: which calldata would the node run?
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_call: both data and input set with different values"}
	}
	payer, nonce, err := DecodeAuthorizationStateCall(data)
	if err != nil {
		return nil, &rpcError{Code: rpcExecution, Message: "execution reverted: " + err.Error()}
	}
	if len(params) == 1 {
		return EncodeBool(h.fac.AuthorizationState(payer, nonce)), nil
	}
	tip := h.fac.chainTip()
	block, err := decodeBlock(params[1], tip)
	if err != nil {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "eth_call: " + err.Error()}
	}
	if block > tip {
		return nil, &rpcError{Code: rpcExecution, Message: "header not found"}
	}
	return EncodeBool(h.fac.authorizationStateAt(authKey{payer, nonce}, block)), nil
}
