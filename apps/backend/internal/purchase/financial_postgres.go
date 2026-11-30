package purchase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

// FinancialPostgres commits purchase stages and uses the same transaction for
// ledger movements, payment events, and terminal idempotency replies.
type FinancialPostgres struct {
	pool     *pgxpool.Pool
	db       *store.Store
	budgets  *budget.Repository
	keys     *idempotency.Repository
	evaluate func(context.Context, pgx.Tx, string, money.Amount) (policy.Decision, error)
}

func NewFinancialPostgres(pool *pgxpool.Pool, budgets *budget.Repository, keys *idempotency.Repository) *FinancialPostgres {
	return &FinancialPostgres{pool: pool, db: store.New(pool), budgets: budgets, keys: keys}
}

// WithPolicy checks spending policy within the reservation transaction.
func (r *FinancialPostgres) WithPolicy(evaluate func(context.Context, pgx.Tx, string, money.Amount) (policy.Decision, error)) *FinancialPostgres {
	r.evaluate = evaluate
	return r
}

func (r *FinancialPostgres) CreatePayment(ctx context.Context, input FinancialRecord, key, token string) (FinancialRecord, error) {
	var result FinancialRecord
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		p, err := store.CreatePurchasePayment(ctx, tx, store.NewPurchasePayment{
			ID: input.ID, AgentID: input.AgentID, ServiceID: input.ServiceID, IdempotencyKey: key,
			Request: input.Request, Amount: input.Amount, Network: input.Network, Asset: input.Asset,
			PayTo: input.PayTo, Payer: stringValue(input.Payer),
		})
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "payments_agent_id_idempotency_key_key" {
				// The reply retention window elapsed. The payment's identity still
				// prevents the same key from creating a second payment.
				return ErrIdempotencyConflict
			}
			return err
		}
		if err := r.keys.AttachPayment(ctx, tx, p.AgentID, key, token, p.ID); err != nil {
			return err
		}
		result, err = fromStoredPayment(p)
		return err
	})
	return result, err
}

func (r *FinancialPostgres) LoadPayment(ctx context.Context, agentID, id string) (FinancialRecord, error) {
	row, err := store.GetPurchasePayment(ctx, r.pool, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.AgentID != agentID) {
		return FinancialRecord{}, ErrNotFound
	}
	if err != nil {
		return FinancialRecord{}, err
	}
	return fromStoredPayment(row)
}

func (r *FinancialPostgres) ReservePayment(ctx context.Context, row FinancialRecord) (FinancialRecord, error) {
	return r.change(ctx, row.ID, func(tx pgx.Tx) error {
		if r.evaluate == nil {
			return errors.New("purchase reservation requires a spending policy evaluator")
		}
		decision, err := r.evaluate(ctx, tx, row.AgentID, row.Amount)
		if err != nil {
			return err
		}
		if !decision.Allowed {
			return PolicyDeniedError{Reason: string(decision.Reason)}
		}
		return store.ApproveAndReserve(ctx, tx, r.budgets, row.ID, row.Version)
	})
}

func (r *FinancialPostgres) SavePreparation(ctx context.Context, row FinancialRecord, prepared PreparedAuthorization) (FinancialRecord, error) {
	data, err := json.Marshal(prepared)
	if err != nil {
		return FinancialRecord{}, err
	}
	auth := authorizationValues(prepared)
	auth.Preparation = data
	return r.change(ctx, row.ID, func(tx pgx.Tx) error {
		return store.PreparePurchasePayment(ctx, tx, row.ID, row.Version, auth)
	})
}

func (r *FinancialPostgres) SaveSignature(ctx context.Context, row FinancialRecord, header string) (FinancialRecord, error) {
	if row.Prepared == nil {
		return FinancialRecord{}, errors.New("cannot store a signature without its preparation")
	}
	return r.change(ctx, row.ID, func(tx pgx.Tx) error {
		return store.MarkPurchasePaymentSigned(ctx, tx, row.ID, row.Version, store.SignedPurchasePayment{
			PurchaseAuthorization: authorizationValues(*row.Prepared), Payload: header,
		})
	})
}

func (r *FinancialPostgres) MarkSubmitted(ctx context.Context, row FinancialRecord, key, token string) (FinancialRecord, error) {
	return r.change(ctx, row.ID, func(tx pgx.Tx) error {
		if err := r.keys.HoldSubmission(ctx, tx, row.AgentID, key, token, row.ID); err != nil {
			return err
		}
		return store.MarkPurchasePaymentSubmitted(ctx, tx, row.ID, row.Version, row.SubmissionBlock)
	})
}

func (r *FinancialPostgres) FinishPayment(ctx context.Context, row FinancialRecord, event payment.Event, outcome Outcome, key, token string) (FinancialRecord, error) {
	if event == payment.EventOutcomeUnknown {
		return r.change(ctx, row.ID, func(tx pgx.Tx) error {
			return store.MarkPurchasePaymentUnknown(ctx, tx, row.ID, row.Version, store.PurchasePaymentUnknown{
				Reason: "settlement_unconfirmed", TxHash: stringValue(outcome.TxHash),
			})
		})
	}
	var result FinancialRecord
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var response json.RawMessage
		if outcome.Response != nil {
			data, err := json.Marshal(outcome.Response)
			if err != nil {
				return err
			}
			response = data
		}
		reason := outcome.Reason
		if reason == "" {
			reason = string(event)
		}
		if err := store.CompletePurchasePayment(ctx, tx, r.budgets, row.ID, payment.State(row.State), row.Version, store.PurchasePaymentCompletion{
			Event: event, Reason: reason, TxHash: stringValue(outcome.TxHash), UpstreamResponse: response,
		}); err != nil {
			return err
		}
		p, err := store.GetPurchasePayment(ctx, tx, row.ID)
		if err != nil {
			return err
		}
		result, err = fromStoredPayment(p)
		if err != nil {
			return err
		}
		reply, err := terminalReplay(result)
		if err != nil {
			return err
		}
		return r.keys.Complete(ctx, tx, row.AgentID, key, token, reply)
	})
	return result, err
}

// TerminalReplay encodes a stored terminal payment in the purchase replay format.
func TerminalReplay(p store.PurchasePayment) (idempotency.Response, error) {
	record, err := fromStoredPayment(p)
	if err != nil {
		return idempotency.Response{}, err
	}
	return terminalReplay(record)
}

func terminalReplay(record FinancialRecord) (idempotency.Response, error) {
	var status int
	switch record.State {
	case StateSettled:
		status = http.StatusOK
	case StateDenied:
		status = http.StatusUnprocessableEntity
	case StateFailed:
		status = http.StatusBadGateway
	default:
		return idempotency.Response{}, fmt.Errorf("cannot encode terminal replay for payment in %s", record.State)
	}
	body, err := json.Marshal(Envelope{Payment: record.Payment, Response: record.Response})
	if err != nil {
		return idempotency.Response{}, err
	}
	return idempotency.Response{StatusCode: status, Body: body}, nil
}

func (r *FinancialPostgres) change(ctx context.Context, id string, write func(pgx.Tx) error) (FinancialRecord, error) {
	var result FinancialRecord
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		p, err := store.GetPurchasePayment(ctx, tx, id)
		if err != nil {
			return err
		}
		result, err = fromStoredPayment(p)
		return err
	})
	return result, err
}

func authorizationValues(prepared PreparedAuthorization) store.PurchaseAuthorization {
	auth := prepared.Authorization
	return store.PurchaseAuthorization{
		Payer: auth.From.Hex(), Nonce: auth.Nonce, ValidAfter: time.Unix(auth.ValidAfter, 0),
		ValidBefore: time.Unix(auth.ValidBefore, 0),
	}
}

func fromStoredPayment(p store.PurchasePayment) (FinancialRecord, error) {
	row := FinancialRecord{Payment: Payment{
		ID: p.ID, AgentID: p.AgentID, ServiceID: p.ServiceID, State: State(p.State), Amount: p.Amount,
		Network: p.Network, Asset: p.Asset, PayTo: p.PayTo, TxHash: p.TxHash,
		CreatedAt: p.CreatedAt.UTC(), SettledAt: p.SettledAt, DenialReason: p.DenialReason,
	}, Version: p.Version, Request: p.Request, Signed: stringValue(p.SignedPayload)}
	if p.Payer != "" {
		row.Payer = &p.Payer
	}
	if p.SettledAt != nil {
		settledAt := p.SettledAt.UTC()
		row.SettledAt = &settledAt
	}
	if len(p.UpstreamResponse) > 0 {
		if err := json.Unmarshal(p.UpstreamResponse, &row.Response); err != nil {
			return FinancialRecord{}, fmt.Errorf("decode stored upstream response: %w", err)
		}
	}
	if len(p.Preparation) > 0 {
		var prepared PreparedAuthorization
		if err := json.Unmarshal(p.Preparation, &prepared); err != nil {
			return FinancialRecord{}, fmt.Errorf("decode stored payment preparation: %w", err)
		}
		auth := authorizationValues(prepared)
		if p.ValidAfter == nil || p.ValidBefore == nil || !auth.ValidAfter.Equal(*p.ValidAfter) ||
			!auth.ValidBefore.Equal(*p.ValidBefore) || !strings.EqualFold(auth.Payer, p.Payer) ||
			!bytes.Equal(auth.Nonce[:], p.Nonce) {
			return FinancialRecord{}, errors.New("stored preparation does not match its durable authorization")
		}
		row.Prepared = &prepared
	}
	return row, nil
}

func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
