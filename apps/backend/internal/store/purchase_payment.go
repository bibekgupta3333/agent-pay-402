package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

// NewPurchasePayment holds the request and payment terms selected for a purchase.
// Payer may be empty until PreparePurchasePayment records the wallet address.
type NewPurchasePayment struct {
	ID                                 string
	AgentID, ServiceID, IdempotencyKey string
	Request                            json.RawMessage
	Amount                             money.Amount
	Network, Asset, PayTo, Payer       string
}

// PurchasePayment is the durable payment record used to resume and read purchases.
// Authorization fields are nullable for records created before preparation.
type PurchasePayment struct {
	NewPurchasePayment
	State                   payment.State
	Version                 int
	Nonce                   []byte
	ValidAfter, ValidBefore *time.Time
	SignedPayload           *string
	Decision, DenialReason  *string
	TxHash, FailureReason   *string
	UpstreamResponse        json.RawMessage
	Preparation             json.RawMessage
	CreatedAt, UpdatedAt    time.Time
	SettledAt               *time.Time
}

// PurchasePaymentEvent is one entry in the payment's ordered history.
type PurchasePaymentEvent struct {
	ID        int64
	PaymentID string
	FromState *payment.State
	ToState   payment.State
	Event     payment.Event
	Note      *string
	CreatedAt time.Time
}

// PurchaseAuthorization holds the EIP-3009 values persisted before signing.
type PurchaseAuthorization struct {
	Payer                   string
	Nonce                   [32]byte
	ValidAfter, ValidBefore time.Time
	Preparation             json.RawMessage
}

// SignedPurchasePayment couples the prepared authorization with its opaque base64 payload.
type SignedPurchasePayment struct {
	PurchaseAuthorization
	Payload string
}

// PurchasePaymentCompletion carries the terminal D-13 event and its evidence.
// TxHash may be omitted for a denial or failure. UpstreamResponse is optional.
type PurchasePaymentCompletion struct {
	Event            payment.Event
	Reason, TxHash   string
	UpstreamResponse json.RawMessage
}

// PurchasePaymentUnknown carries the reason and any transaction hash observed on submit.
type PurchasePaymentUnknown struct {
	Reason, TxHash string
}

const purchasePaymentColumns = `id, agent_id, service_id, idempotency_key, request, amount,
	network, asset, pay_to, payer, state, version, nonce, valid_after, valid_before,
	signed_payload #>> '{}', decision, denial_reason, tx_hash, failure_reason,
	upstream_response, authorization_preparation, created_at, updated_at, settled_at`

func scanPurchasePayment(row pgx.Row) (PurchasePayment, error) {
	var p PurchasePayment
	err := row.Scan(&p.ID, &p.AgentID, &p.ServiceID, &p.IdempotencyKey, &p.Request, &p.Amount,
		&p.Network, &p.Asset, &p.PayTo, &p.Payer, &p.State, &p.Version, &p.Nonce,
		&p.ValidAfter, &p.ValidBefore, &p.SignedPayload, &p.Decision, &p.DenialReason,
		&p.TxHash, &p.FailureReason, &p.UpstreamResponse, &p.Preparation, &p.CreatedAt, &p.UpdatedAt, &p.SettledAt)
	if err != nil {
		return PurchasePayment{}, fmt.Errorf("read purchase payment: %w", err)
	}
	return p, nil
}

// CreatePurchasePayment inserts a CREATED payment and its initial event in tx.
func CreatePurchasePayment(ctx context.Context, tx pgx.Tx, in NewPurchasePayment) (PurchasePayment, error) {
	const query = `
		WITH created AS (
			INSERT INTO payments
				(id, agent_id, service_id, idempotency_key, request, amount, network, asset, pay_to, payer, state)
			VALUES (COALESCE(NULLIF($10, '')::uuid, gen_random_uuid()), $1, $2, $3, $4, $5, $6, $7, $8, $9, 'CREATED')
			RETURNING *
		), history AS (
			INSERT INTO payment_events (payment_id, to_state, event, created_at)
			SELECT id, state, 'created', created_at FROM created
		)
		SELECT ` + purchasePaymentColumns + ` FROM created`
	return scanPurchasePayment(tx.QueryRow(ctx, query, in.AgentID, in.ServiceID, in.IdempotencyKey,
		in.Request, in.Amount, in.Network, in.Asset, in.PayTo, in.Payer, in.ID))
}

// GetPurchasePayment loads a payment by ID, returning pgx.ErrNoRows if absent.
func GetPurchasePayment(ctx context.Context, q Querier, id string) (PurchasePayment, error) {
	return scanPurchasePayment(q.QueryRow(ctx, `SELECT `+purchasePaymentColumns+` FROM payments WHERE id = $1`, id))
}

// GetPurchasePaymentByKey loads a payment by its agent-scoped idempotency key.
func GetPurchasePaymentByKey(ctx context.Context, q Querier, agentID, key string) (PurchasePayment, error) {
	const query = `SELECT ` + purchasePaymentColumns + ` FROM payments WHERE agent_id = $1 AND idempotency_key = $2`
	return scanPurchasePayment(q.QueryRow(ctx, query, agentID, key))
}

// ListPurchasePaymentEvents returns history in append order.
func ListPurchasePaymentEvents(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, id string) ([]PurchasePaymentEvent, error) {
	const query = `SELECT id, payment_id, from_state, to_state, event, note, created_at
		FROM payment_events WHERE payment_id = $1 ORDER BY id`
	rows, err := q.Query(ctx, query, id)
	if err != nil {
		return nil, fmt.Errorf("query purchase payment events: %w", err)
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[PurchasePaymentEvent])
	if err != nil {
		return nil, fmt.Errorf("read purchase payment events: %w", err)
	}
	return events, nil
}

// PreparePurchasePayment records the authorization once, keeping the state RESERVED
// and incrementing the version. Commit tx before signing with the stored values.
func PreparePurchasePayment(ctx context.Context, tx pgx.Tx, id string, version int, auth PurchaseAuthorization) error {
	if auth.Payer == "" || auth.ValidAfter.IsZero() || !auth.ValidBefore.After(auth.ValidAfter) ||
		auth.ValidAfter.Nanosecond()%1000 != 0 || auth.ValidBefore.Nanosecond()%1000 != 0 {
		return fmt.Errorf("prepare payment %s: invalid payer or authorization window", id)
	}

	const query = `
		UPDATE payments
		SET payer = $3, nonce = $4, valid_after = $5, valid_before = $6,
		    authorization_preparation = $7,
		    version = version + 1, updated_at = statement_timestamp()
		WHERE id = $1 AND state = 'RESERVED' AND version = $2
		  AND nonce IS NULL AND valid_after IS NULL AND valid_before IS NULL
		  AND signed_payload IS NULL AND (payer = '' OR payer = $3)`
	tag, err := tx.Exec(ctx, query, id, version, auth.Payer, auth.Nonce[:], auth.ValidAfter, auth.ValidBefore, auth.Preparation)
	return checkPurchasePaymentUpdate(tag, err, id, payment.StateReserved, version)
}

// MarkPurchasePaymentSigned records the payload and SIGNED event only if the
// supplied authorization exactly matches the preparation. Commit tx before submitting.
func MarkPurchasePaymentSigned(ctx context.Context, tx pgx.Tx, id string, version int, signed SignedPurchasePayment) error {
	if signed.Payload == "" || signed.ValidAfter.Nanosecond()%1000 != 0 || signed.ValidBefore.Nanosecond()%1000 != 0 {
		return fmt.Errorf("sign payment %s: empty payload or imprecise authorization window", id)
	}

	const query = `
		WITH moved AS (
			UPDATE payments
			SET state = 'SIGNED', signed_payload = to_jsonb($7::text),
			    version = version + 1, updated_at = statement_timestamp()
			WHERE id = $1 AND state = 'RESERVED' AND version = $2 AND signed_payload IS NULL
			  AND payer = $3 AND nonce = $4 AND valid_after = $5 AND valid_before = $6
			RETURNING id, updated_at
		)
		INSERT INTO payment_events (payment_id, from_state, to_state, event, created_at)
		SELECT id, 'RESERVED', 'SIGNED', 'sign', updated_at FROM moved`
	tag, err := tx.Exec(ctx, query, id, version, signed.Payer, signed.Nonce[:],
		signed.ValidAfter, signed.ValidBefore, signed.Payload)
	return checkPurchasePaymentUpdate(tag, err, id, payment.StateReserved, version)
}

// MarkPurchasePaymentSubmitted records the submission transition and its optional
// chain lower bound in tx. The caller commits tx before sending the authorization.
func MarkPurchasePaymentSubmitted(ctx context.Context, tx pgx.Tx, id string, version int, block *uint64) error {
	var hint int64
	if block != nil {
		number := *block
		if number > math.MaxInt64 {
			return fmt.Errorf("submit payment %s: block number exceeds bigint", id)
		}
		hint = int64(number)
	}
	if _, err := Transition(ctx, tx, id, payment.StateSigned, version, payment.EventSubmit); err != nil {
		return err
	}
	if block != nil {
		if _, err := tx.Exec(ctx, "UPDATE payments SET submitted_block_hint = $2 WHERE id = $1", id, hint); err != nil {
			return fmt.Errorf("record submission block for payment %s: %w", id, err)
		}
	}
	return nil
}

// MarkPurchasePaymentUnknown records an ambiguous SUBMITTED outcome and keeps its hold.
func MarkPurchasePaymentUnknown(ctx context.Context, tx pgx.Tx, id string, version int, outcome PurchasePaymentUnknown) error {
	const query = `
		WITH moved AS (
			UPDATE payments
			SET state = 'UNKNOWN', failure_reason = NULLIF($3, ''),
			    tx_hash = COALESCE(NULLIF($4, ''), tx_hash),
			    version = version + 1, updated_at = statement_timestamp()
			WHERE id = $1 AND state = 'SUBMITTED' AND version = $2
			RETURNING id, updated_at, failure_reason
		)
		INSERT INTO payment_events (payment_id, from_state, to_state, event, note, created_at)
		SELECT id, 'SUBMITTED', 'UNKNOWN', 'outcome_unknown', failure_reason, updated_at FROM moved`
	tag, err := tx.Exec(ctx, query, id, version, outcome.Reason, outcome.TxHash)
	return checkPurchasePaymentUpdate(tag, err, id, payment.StateSubmitted, version)
}

func checkPurchasePaymentUpdate(tag pgconn.CommandTag, err error, id string, from payment.State, version int) error {
	if err != nil {
		return fmt.Errorf("persist purchase payment %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("payment %s at %s version %d: %w", id, from, version, ErrStalePaymentState)
	}
	return nil
}

// CompletePurchasePayment persists a terminal outcome and its event, and settles
// or releases the budget in the same transaction. A failed write restores the
// previous payment and hold even if the caller continues using tx.
func CompletePurchasePayment(ctx context.Context, tx pgx.Tx, budgets *budget.Repository, id string, from payment.State, version int, result PurchasePaymentCompletion) error {
	next, err := payment.Next(from, result.Event)
	if err != nil {
		return fmt.Errorf("complete payment %s: %w", id, err)
	}
	if next != payment.StateDenied && next != payment.StateFailed && next != payment.StateSettled {
		return fmt.Errorf("complete payment %s requires a terminal event: %w", id, payment.ErrIllegalTransition)
	}
	if next != payment.StateDenied && budgets == nil {
		return fmt.Errorf("complete payment %s requires a budget repository", id)
	}
	if result.Event == payment.EventSettleOK && result.TxHash == "" {
		return fmt.Errorf("complete payment %s: missing settlement transaction hash", id)
	}

	return pgx.BeginFunc(ctx, tx, func(completionTx pgx.Tx) error {
		const query = `
			WITH moved AS (
				UPDATE payments
				SET state = $2, version = version + 1, updated_at = statement_timestamp(),
				    decision = CASE WHEN $2 = 'DENIED' THEN 'deny' ELSE 'allow' END,
				    denial_reason = CASE WHEN $2 = 'DENIED' THEN NULLIF($6, '') END,
				    failure_reason = CASE WHEN $2 = 'FAILED' THEN NULLIF($6, '') END,
				    tx_hash = COALESCE(NULLIF($7, ''), tx_hash),
				    settled_at = CASE WHEN $2 = 'SETTLED' THEN statement_timestamp() END,
				    upstream_response = $8
				WHERE id = $1 AND state = $3 AND version = $4
				RETURNING id, agent_id, amount, updated_at
			), history AS (
				INSERT INTO payment_events (payment_id, from_state, to_state, event, note, created_at)
				SELECT id, $3, $2, $5, NULLIF($6, ''), updated_at FROM moved
			)
			SELECT agent_id, amount FROM moved`
		var agentID string
		var amount money.Amount
		err := completionTx.QueryRow(ctx, query, id, next, from, version,
			result.Event, result.Reason, result.TxHash, result.UpstreamResponse).Scan(&agentID, &amount)
		switch err {
		case pgx.ErrNoRows:
			return fmt.Errorf("payment %s at %s version %d: %w", id, from, version, ErrStalePaymentState)
		case nil:
		default:
			return fmt.Errorf("complete purchase payment %s: %w", id, err)
		}

		switch next {
		case payment.StateSettled:
			return budgets.Settle(ctx, completionTx, id, agentID, amount)
		case payment.StateFailed:
			return budgets.Release(ctx, completionTx, id, agentID, amount)
		default:
			return nil
		}
	})
}
