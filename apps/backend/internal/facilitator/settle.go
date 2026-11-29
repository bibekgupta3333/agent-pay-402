package facilitator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

var _ Facilitator = (*HTTPClient)(nil)

// Settle calls POST /settle. A definite answer (success true or false, including the non-terminal
// "settlement_pending" with its tx hash, D-18) is a value. Every error after the request may have
// reached the facilitator matches ErrOutcomeUnknown (D-17): a timeout there is never a failed
// payment. Only an error from before a connection existed (ErrUnavailable alone) means the
// facilitator cannot have settled.
func (c *HTTPClient) Settle(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.SettlementResponse, error) {
	res, err := c.settle(ctx, p, r)
	c.logCall(ctx, "settle", p, err, slog.Bool("success", res.Success), slog.String("reason", res.ErrorReason),
		slog.String("transaction", res.Transaction))
	return res, err
}

func (c *HTTPClient) settle(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.SettlementResponse, error) {
	ex, err := c.post(ctx, "/settle", p, r, c.settleTimeout)
	if err != nil {
		if errors.Is(err, errMaybeSent) {
			return x402.SettlementResponse{}, fmt.Errorf("settle: %w: %w", ErrOutcomeUnknown, err)
		}
		return x402.SettlementResponse{}, fmt.Errorf("settle: %w", err)
	}
	unknown := func(format string, a ...any) error {
		return fmt.Errorf("settle: %w: %w", ErrOutcomeUnknown, fmt.Errorf(format, a...))
	}
	if err := ex.statusUsable(); err != nil {
		// A 5xx may come after the broadcast; a proxy may answer for a facilitator that acted.
		return x402.SettlementResponse{}, unknown("%w", err)
	}
	res, err := x402.ParseSettlement(ex.body)
	switch {
	case err != nil:
		return x402.SettlementResponse{}, unknown("%w: HTTP %d: %w", ErrBadResponse, ex.status, err)
	case res.Success && ex.status != http.StatusOK:
		return x402.SettlementResponse{}, unknown("%w: success with HTTP %d", ErrBadResponse, ex.status)
	case res.Payer != "" && !samePayer(res.Payer, p):
		return x402.SettlementResponse{}, unknown("%w: payer %.64q is not the authorization's from", ErrBadResponse, res.Payer)
	}
	return res, nil
}
