package facilitator

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

var _ Facilitator = (*HTTPClient)(nil)

// Settle calls POST /settle. Any answer that passes the checks is a value, including failures
// that leave the outcome open: the caller decides with SettlementResponse.Definite() (D-17,
// D-18). An error is either NotSent (ErrUnavailable: the request provably never reached the
// facilitator) or ErrOutcomeUnknown (it may have, and the transfer may still land). A timeout
// after a connection existed is never a failed payment.
func (c *HTTPClient) Settle(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.SettlementResponse, error) {
	res, err := c.settle(ctx, p, r)
	c.logCall(ctx, "settle", p, err, slog.Bool("success", res.Success), slog.String("reason", res.ErrorReason),
		slog.String("transaction", res.Transaction))
	return res, err
}

func (c *HTTPClient) settle(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.SettlementResponse, error) {
	ex, err := c.post(ctx, "/settle", p, r, c.settleTimeout)
	switch {
	case err != nil && NotSent(err):
		return x402.SettlementResponse{}, fmt.Errorf("settle: %w: %w", ErrUnavailable, err)
	case err != nil:
		// The chain keeps ErrTimeout/ErrCanceled but not ErrUnavailable: a caller testing
		// ErrUnavailable must not read "nothing happened" here.
		return x402.SettlementResponse{}, unknown("%w", err)
	case ex.status >= 500 || ex.status == http.StatusTooManyRequests:
		// A 5xx can come after the broadcast; a proxy may answer for a facilitator that acted.
		return x402.SettlementResponse{}, unknown("HTTP %d", ex.status)
	case !ex.ok() && (ex.status < 400 || ex.status >= 500):
		return x402.SettlementResponse{}, unknown("%w: HTTP %d", ErrBadResponse, ex.status)
	}
	res, err := x402.ParseSettlement(ex.body)
	switch {
	case err != nil:
		return x402.SettlementResponse{}, unknown("%w: HTTP %d: %w", ErrBadResponse, ex.status, err)
	// A success must be a plain 200: the reference facilitator answers 200 for a settled
	// payment, and 201/202 would suggest "accepted for later", not "settled".
	case res.Success && ex.status != http.StatusOK:
		return x402.SettlementResponse{}, unknown("%w: success with HTTP %d", ErrBadResponse, ex.status)
	case res.Payer != "" && !samePayer(res.Payer, p):
		return x402.SettlementResponse{}, unknown("%w: payer %.64q is not the authorization's from", ErrBadResponse, res.Payer)
	// exact moves exactly the required amount (D-03, D-08); a success reporting anything else
	// is not the transfer we asked for.
	case res.Success && res.Amount != nil && *res.Amount != r.Amount:
		return x402.SettlementResponse{}, unknown("%w: settled amount %s, required %s", ErrBadResponse, res.Amount, r.Amount)
	}
	return res, nil
}

// unknown builds a Settle error that matches ErrOutcomeUnknown.
func unknown(format string, a ...any) error {
	return fmt.Errorf("settle: %w: %w", ErrOutcomeUnknown, fmt.Errorf(format, a...))
}
