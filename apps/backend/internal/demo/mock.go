package demo

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
)

// MockController speaks only the sandbox facilitator's fault and fake-chain APIs.
type MockController struct {
	base   *url.URL
	client http.Client
}

func NewMockController(baseURL string, client *http.Client) (*MockController, error) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "http" && base.Scheme != "https") ||
		base.ForceQuery || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("demo: invalid mock facilitator URL")
	}
	bounded, err := noRedirectClient(client)
	if err != nil {
		return nil, err
	}
	return &MockController{base: base, client: bounded}, nil
}

func (m *MockController) ArmLostResponse(ctx context.Context, payer string) error {
	if !common.IsHexAddress(payer) {
		return errors.New("demo: invalid dedicated payer")
	}
	req := mockfac.ScenarioRequest{Name: string(mockfac.ScenarioSettleLostResponse), Count: 1, Payer: payer}
	var ack mockfac.ScenarioRequest
	if err := postJSON(ctx, &m.client, m.base.JoinPath("_scenario").String(), "", req, &ack); err != nil {
		return err
	}
	if ack != req {
		return errors.New("demo: mock did not acknowledge the payer-scoped fault")
	}
	return nil
}

// Settlements counts mock AuthorizationUsed events for this dedicated payer and
// requires the worker's transaction hash to be among them.
func (m *MockController) Settlements(ctx context.Context, payer, txHash string) (int, error) {
	topic := crypto.Keccak256Hash([]byte("AuthorizationUsed(address,bytes32)"))
	filter := map[string]any{
		"fromBlock": "earliest", "toBlock": "latest", "address": evm.BaseSepoliaUSDC,
		"topics": []common.Hash{topic, common.BytesToHash(common.HexToAddress(payer).Bytes())},
	}
	request := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "eth_getLogs", "params": []any{filter}}
	var reply struct {
		Result []struct {
			TxHash common.Hash `json:"transactionHash"`
		}
		Error *struct{ Code int }
	}
	if err := postJSON(ctx, &m.client, m.base.JoinPath("rpc").String(), "", request, &reply); err != nil {
		return 0, err
	}
	if reply.Error != nil || reply.Result == nil {
		return 0, errors.New("demo: mock chain log query failed")
	}
	for _, log := range reply.Result {
		if log.TxHash == common.HexToHash(txHash) {
			return len(reply.Result), nil
		}
	}
	return 0, nil
}
