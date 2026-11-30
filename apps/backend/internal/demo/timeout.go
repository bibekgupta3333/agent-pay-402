package demo

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
)

type timeoutScenario struct {
	mock *MockController
	read func(context.Context, string, string) (SettlementEvidence, error)
}

// WithSettlementTimeout enables the scenario with a mock fault control and
// a read-only view of the independent worker's results.
func (s *Service) WithSettlementTimeout(mock *MockController, db *PostgresBackend) *Service {
	if s != nil && mock != nil && db != nil {
		s.timeout = &timeoutScenario{mock: mock, read: db.SettlementEvidence}
	}
	return s
}

type SettlementEvidence struct {
	State       payment.State
	Held        money.Amount
	TxHash      string
	ByReconcile bool
}

func (s *Service) runTimeout(ctx context.Context, run *Run, a agent.Created, observed map[string]string) error {
	payer := a.Agent.WalletAddress
	if err := s.timeout.mock.ArmLostResponse(ctx, payer); err != nil {
		return err
	}
	key := "demo:" + run.ID + ":2"
	initial, err := s.buyer.Purchase(ctx, a.APIKey, key, marketDataID)
	run.Steps = append(run.Steps, Step{N: 2, Action: "purchase", Detail: "Market data with a lost mock settlement response",
		Result: map[string]any{"http_status": initial.Status, "state": initial.State, "payment_id": initial.PaymentID}})
	if err != nil || initial.Status != http.StatusAccepted || initial.State != purchase.StateUnknown ||
		initial.PaymentID == "" || initial.TxHash != nil {
		return nil // The failed initial check and missing follow-up observations appear in the run.
	}
	observed["initial_state"] = string(initial.State)

	evidence, err := s.timeout.wait(ctx, run.AgentID, initial.PaymentID)
	if err != nil {
		return err
	}
	observed["reserved_while_unknown"] = evidence.Held.String()
	observed["reconciled_state"] = string(evidence.State)
	observed["chain_resolution"] = strconv.FormatBool(evidence.ByReconcile && evidence.TxHash != "")
	run.Steps = append(run.Steps, Step{N: 3, Action: "wait_for_reconciliation", Detail: "Wait up to 60 seconds for the worker",
		Result: map[string]any{"state": evidence.State, "tx_hash": evidence.TxHash, "reserved_while_unknown": evidence.Held}})
	if !evidence.ByReconcile || evidence.State != payment.StateSettled || evidence.TxHash == "" {
		return nil
	}
	replay, err := s.buyer.Purchase(ctx, a.APIKey, key, marketDataID)
	observed["terminal_replay"] = strconv.FormatBool(err == nil && replay.settled() && replay.Replayed &&
		replay.PaymentID == initial.PaymentID && replay.TxHash != nil && *replay.TxHash == evidence.TxHash)
	transfers, err := s.timeout.mock.Settlements(ctx, payer, evidence.TxHash)
	if err != nil {
		return err
	}
	observed["mock_settlements"] = strconv.Itoa(transfers)
	return nil
}

func (s *timeoutScenario) wait(ctx context.Context, agentID, paymentID string) (SettlementEvidence, error) {
	waitCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var last SettlementEvidence
	for {
		evidence, err := s.read(waitCtx, agentID, paymentID)
		if err != nil {
			if ctx.Err() == nil && waitCtx.Err() != nil {
				return last, nil
			}
			return last, fmt.Errorf("read demo settlement: %w", err)
		}
		last = evidence
		if last.State == payment.StateSettled || last.State == payment.StateFailed {
			return last, nil
		}
		select {
		case <-waitCtx.Done():
			return last, ctx.Err()
		case <-ticker.C:
		}
	}
}
