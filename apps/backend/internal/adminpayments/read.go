package adminpayments

import (
	"context"
	"encoding/hex"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

type page struct {
	Data       []store.PaymentSummary `json:"data"`
	NextCursor *string                `json:"next_cursor"`
}

type detail struct {
	store.PaymentSummary
	Decision       *string        `json:"decision"`
	FailureReason  *string        `json:"failure_reason"`
	IdempotencyKey string         `json:"idempotency_key"`
	X402           *authorization `json:"x402"`
	Events         []event        `json:"events"`
	Ledger         []posting      `json:"ledger"`
	Version        int            `json:"version"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

type authorization struct {
	Version     int       `json:"version"`
	Scheme      string    `json:"scheme"`
	Network     string    `json:"network"`
	Asset       string    `json:"asset"`
	PayTo       string    `json:"pay_to"`
	Payer       string    `json:"payer"`
	Nonce       string    `json:"nonce"`
	ValidAfter  time.Time `json:"valid_after"`
	ValidBefore time.Time `json:"valid_before"`
	TxHash      *string   `json:"tx_hash"`
}

type event struct {
	From  *payment.State `json:"from"`
	To    payment.State  `json:"to"`
	Event payment.Event  `json:"event"`
	At    time.Time      `json:"at"`
	Note  *string        `json:"note,omitempty"`
}

type posting struct {
	EntryID int64        `json:"entry_id"`
	Kind    ledger.Kind  `json:"kind"`
	Account string       `json:"account"`
	Amount  money.Amount `json:"amount"`
	At      time.Time    `json:"at"`
}

type filter struct {
	state              *payment.State
	agentID, serviceID *string
	from, to           *time.Time
	after              *agent.Cursor
	limit              int
	statsObserved      bool
}

func listPayments(ctx context.Context, db *pgxpool.Pool, f filter) (page, error) {
	const query = `SELECT ` + store.PaymentSummaryColumns + ` FROM payments
WHERE ($1::text IS NULL OR state = $1)
  AND ($2::uuid IS NULL OR agent_id = $2)
  AND ($3::uuid IS NULL OR service_id = $3)
  AND ($4::timestamptz IS NULL OR created_at >= $4)
  AND ($5::timestamptz IS NULL OR created_at < $5)
  AND ($6::timestamptz IS NULL OR (created_at, id) < ($6, $7::uuid))
  AND (NOT $9::boolean OR EXISTS (
    SELECT 1
    FROM outbox_events AS event
    JOIN processed_events AS processed ON processed.event_id = event.id AND processed.consumer = $10
    WHERE event.payment_id = payments.id AND event.type = 'payment.' || lower(payments.state)
  ))
ORDER BY created_at DESC, id DESC
LIMIT $8`
	var afterTime *time.Time
	var afterID *string
	if f.after != nil {
		afterTime, afterID = &f.after.CreatedAt, &f.after.ID
	}
	rows, err := db.Query(ctx, query, f.state, f.agentID, f.serviceID, dateBound(f.from), dateBound(f.to),
		afterTime, afterID, f.limit+1, f.statsObserved, events.StatsConsumer)
	if err != nil {
		return page{}, err
	}
	data, err := pgx.CollectRows(rows, pgx.RowToStructByPos[store.PaymentSummary])
	if err != nil {
		return page{}, err
	}
	for i := range data {
		data[i].CreatedAt = data[i].CreatedAt.UTC()
	}
	result := page{Data: data}
	if len(data) > f.limit {
		last := data[f.limit-1]
		cursor := agent.EncodeCursor(agent.Cursor{CreatedAt: last.CreatedAt, ID: last.ID})
		result.Data, result.NextCursor = data[:f.limit], &cursor
	}
	return result, nil
}

// PostgreSQL stores microseconds. Rounding each bound up preserves the inclusive
// lower and exclusive upper comparisons for fractional timestamps.
func dateBound(at *time.Time) *time.Time {
	if at == nil || at.Nanosecond()%1000 == 0 {
		return at
	}
	bound := at.Truncate(time.Microsecond).Add(time.Microsecond)
	return &bound
}

// Each resource reads one repeatable snapshot and distinguishes missing payments from empty history.
func withPayment[T any](c *gin.Context, db *pgxpool.Pool, read func(context.Context, pgx.Tx, string) (T, error)) {
	id := c.Param("id")
	if !ids.Valid(id) {
		write(c, nil, pgx.ErrNoRows)
		return
	}
	ctx := c.Request.Context()
	var value T
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, db, options, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT 1 FROM payments WHERE id = $1`, id).Scan(new(int)); err != nil {
			return err
		}
		var err error
		value, err = read(ctx, tx, id)
		return err
	})
	write(c, value, err)
}

func readDetail(ctx context.Context, tx pgx.Tx, id string) (detail, error) {
	// Select only display metadata. The signed payload, prepared authorization,
	// original request and untrusted upstream response never enter this read path.
	const query = `SELECT ` + store.PaymentSummaryColumns + `,
		decision, failure_reason, idempotency_key, version, updated_at,
		network, asset, pay_to, payer, nonce, valid_after, valid_before, tx_hash
		FROM payments WHERE id = $1`
	var result detail
	var auth authorization
	var nonce []byte
	var validAfter, validBefore *time.Time
	err := tx.QueryRow(ctx, query, id).Scan(
		&result.ID, &result.AgentID, &result.ServiceID, &result.State, &result.Amount, &result.CreatedAt, &result.DenialReason,
		&result.Decision, &result.FailureReason, &result.IdempotencyKey, &result.Version, &result.UpdatedAt,
		&auth.Network, &auth.Asset, &auth.PayTo, &auth.Payer, &nonce, &validAfter, &validBefore, &auth.TxHash,
	)
	if err != nil {
		return detail{}, err
	}
	result.CreatedAt, result.UpdatedAt = result.CreatedAt.UTC(), result.UpdatedAt.UTC()
	if len(nonce) == 32 && validAfter != nil && validBefore != nil && auth.Payer != "" {
		auth.Version, auth.Scheme = x402.Version, x402.SchemeExact
		auth.Nonce = "0x" + hex.EncodeToString(nonce)
		auth.ValidAfter, auth.ValidBefore = validAfter.UTC(), validBefore.UTC()
		result.X402 = &auth
	}
	result.Events, err = readEvents(ctx, tx, id)
	if err != nil {
		return detail{}, err
	}
	result.Ledger, err = readLedger(ctx, tx, id)
	return result, err
}

func readEvents(ctx context.Context, tx pgx.Tx, id string) ([]event, error) {
	history, err := store.ListPurchasePaymentEvents(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	events := make([]event, 0, len(history))
	for _, e := range history {
		events = append(events, event{From: e.FromState, To: e.ToState, Event: e.Event, At: e.CreatedAt.UTC(), Note: e.Note})
	}
	return events, nil
}

func readLedger(ctx context.Context, tx pgx.Tx, id string) ([]posting, error) {
	const query = `
SELECT e.id, e.kind, a.code, p.amount, e.created_at
FROM journal_entries e JOIN postings p ON p.entry_id = e.id JOIN accounts a ON a.id = p.account_id
WHERE e.payment_id = $1 ORDER BY e.id, p.id`
	rows, err := tx.Query(ctx, query, id)
	if err != nil {
		return nil, err
	}
	postings, err := pgx.CollectRows(rows, pgx.RowToStructByPos[posting])
	if err != nil {
		return nil, err
	}
	for i := range postings {
		postings[i].At = postings[i].At.UTC()
	}
	return postings, nil
}
