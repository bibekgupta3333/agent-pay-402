//go:build integration

package store_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestPurchasePaymentSurvivesClaimExpiry(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	clk := clock.NewFake(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC))
	journal := ledger.New(pool)
	budgets := budget.New(journal, clk)
	keys := idempotency.New(db, clk)
	in := purchasePaymentInput(t, pool)
	claim, err := keys.Begin(ctx, in.AgentID, in.IdempotencyKey, sha256.Sum256(in.Request))
	if err != nil {
		t.Fatal(err)
	}

	var created store.PurchasePayment
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		var err error
		created, err = store.CreatePurchasePayment(ctx, tx, in)
		if err != nil {
			return err
		}
		return keys.AttachPayment(ctx, tx, in.AgentID, in.IdempotencyKey, claim.LeaseToken, created.ID)
	})
	if created.State != payment.StateCreated || created.Version != 1 || created.ServiceID != in.ServiceID ||
		created.Amount != in.Amount || created.Network != in.Network || created.Asset != in.Asset ||
		created.PayTo != in.PayTo || !json.Valid(created.Request) || created.Nonce != nil ||
		created.ValidAfter != nil || created.ValidBefore != nil || created.SignedPayload != nil ||
		created.UpstreamResponse != nil {
		t.Fatalf("created payment = %+v", created)
	}
	if _, err := store.GetPurchasePaymentByKey(ctx, pool, in.ServiceID, in.IdempotencyKey); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("lookup under another agent = %v", err)
	}
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		if err := budgets.Fund(ctx, tx, in.AgentID, in.Amount); err != nil {
			return err
		}
		return store.ApproveAndReserve(ctx, tx, budgets, created.ID, created.Version)
	})
	reserved := loadPurchasePayment(t, pool, created.ID)
	auth := store.PurchaseAuthorization{
		Payer: "0x0000000000000000000000000000000000000001",
		Nonce: [32]byte{0, 255, 2, 3}, ValidAfter: clk.Now(), ValidBefore: clk.Now().Add(2 * time.Minute),
	}
	signed := store.SignedPurchasePayment{PurchaseAuthorization: auth, Payload: "AAH+/w=="}
	requireStalePaymentWrite(t, db, func(tx pgx.Tx) error {
		return store.MarkPurchasePaymentSigned(ctx, tx, created.ID, reserved.Version, signed)
	})
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		return store.PreparePurchasePayment(ctx, tx, created.ID, reserved.Version, auth)
	})

	prepared := loadPurchasePayment(t, pool, created.ID)
	if prepared.State != payment.StateReserved || prepared.Version != reserved.Version+1 ||
		prepared.Payer != auth.Payer || !bytes.Equal(prepared.Nonce, auth.Nonce[:]) ||
		prepared.ValidAfter == nil || !prepared.ValidAfter.Equal(auth.ValidAfter) ||
		prepared.ValidBefore == nil || !prepared.ValidBefore.Equal(auth.ValidBefore) || prepared.SignedPayload != nil {
		t.Fatalf("prepared payment = %+v", prepared)
	}
	requireStalePaymentWrite(t, db, func(tx pgx.Tx) error {
		return store.PreparePurchasePayment(ctx, tx, created.ID, prepared.Version, auth)
	})
	requireStalePaymentWrite(t, db, func(tx pgx.Tx) error {
		return store.MarkPurchasePaymentSigned(ctx, tx, created.ID, reserved.Version, signed)
	})
	for _, mismatch := range []func(*store.SignedPurchasePayment){
		func(s *store.SignedPurchasePayment) { s.Nonce[31]++ },
		func(s *store.SignedPurchasePayment) { s.Payer += "wrong" },
		func(s *store.SignedPurchasePayment) { s.ValidAfter = s.ValidAfter.Add(time.Second) },
		func(s *store.SignedPurchasePayment) { s.ValidBefore = s.ValidBefore.Add(time.Second) },
	} {
		wrong := signed
		mismatch(&wrong)
		requireStalePaymentWrite(t, db, func(tx pgx.Tx) error {
			return store.MarkPurchasePaymentSigned(ctx, tx, created.ID, prepared.Version, wrong)
		})
	}
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		return store.MarkPurchasePaymentSigned(ctx, tx, created.ID, prepared.Version, signed)
	})
	stored, err := store.GetPurchasePaymentByKey(ctx, pool, in.AgentID, in.IdempotencyKey)
	if err != nil || stored.State != payment.StateSigned || stored.SignedPayload == nil || *stored.SignedPayload != signed.Payload {
		t.Fatalf("signed payment = %+v, error = %v", stored, err)
	}
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		_, err := store.Transition(ctx, tx, created.ID, payment.StateSigned, stored.Version, payment.EventSubmit)
		return err
	})
	submitted := loadPurchasePayment(t, pool, created.ID)
	hash := "0x" + strings.Repeat("ad", 32)
	outcome := store.PurchasePaymentUnknown{Reason: "submit timeout", TxHash: hash}
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		return store.MarkPurchasePaymentUnknown(ctx, tx, created.ID, submitted.Version, outcome)
	})
	requireStalePaymentWrite(t, db, func(tx pgx.Tx) error {
		return store.MarkPurchasePaymentUnknown(ctx, tx, created.ID, submitted.Version, outcome)
	})
	unknown := loadPurchasePayment(t, pool, created.ID)
	if unknown.State != payment.StateUnknown || unknown.FailureReason == nil || *unknown.FailureReason != outcome.Reason ||
		unknown.TxHash == nil || *unknown.TxHash != hash || unknown.SignedPayload == nil || *unknown.SignedPayload != signed.Payload ||
		unknown.Version != submitted.Version+1 {
		t.Fatalf("unknown payment = %+v", unknown)
	}
	requirePurchaseBudget(t, pool, journal, in.AgentID, in.Amount, 0)

	result := store.PurchasePaymentCompletion{
		Event: payment.EventChainUsed, UpstreamResponse: json.RawMessage(`{"status":200,"body":{"ok":true}}`),
	}
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		if err := store.CompletePurchasePayment(ctx, tx, budgets, created.ID, unknown.State, unknown.Version, result); err != nil {
			return err
		}
		return keys.Complete(ctx, tx, in.AgentID, in.IdempotencyKey, claim.LeaseToken,
			idempotency.Response{StatusCode: 200, Body: json.RawMessage(`{"claim":"reply"}`)})
	})
	requireStalePaymentWrite(t, db, func(tx pgx.Tx) error {
		return store.CompletePurchasePayment(ctx, tx, budgets, created.ID, unknown.State, unknown.Version, result)
	})
	requirePurchaseBudget(t, pool, journal, in.AgentID, 0, in.Amount)

	clk.Advance(8 * 24 * time.Hour)
	if n, err := keys.PurgeExpired(ctx); err != nil || n != 1 {
		t.Fatalf("purge expired claims = %d, %v", n, err)
	}
	for _, get := range []func() (store.PurchasePayment, error){
		func() (store.PurchasePayment, error) { return store.GetPurchasePayment(ctx, pool, created.ID) },
		func() (store.PurchasePayment, error) {
			return store.GetPurchasePaymentByKey(ctx, pool, in.AgentID, in.IdempotencyKey)
		},
	} {
		settled, err := get()
		if err != nil || settled.State != payment.StateSettled || settled.Version != unknown.Version+1 ||
			settled.SettledAt == nil || !settled.SettledAt.Equal(settled.UpdatedAt) ||
			settled.TxHash == nil || *settled.TxHash != hash || settled.FailureReason != nil {
			t.Fatalf("settled payment = %+v, error = %v", settled, err)
		}
		var upstream struct {
			Status int
			Body   struct{ OK bool }
		}
		if err := json.Unmarshal(settled.UpstreamResponse, &upstream); err != nil || upstream.Status != 200 || !upstream.Body.OK {
			t.Fatalf("durable upstream response = %s, error = %v", settled.UpstreamResponse, err)
		}
	}

	history := requirePurchaseEvents(t, pool, created.ID, "created", payment.EventPolicyAllow,
		payment.EventReserve, payment.EventSign, payment.EventSubmit, payment.EventOutcomeUnknown, payment.EventChainUsed)
	if history[0].FromState != nil || history[0].ToState != payment.StateCreated ||
		history[5].Note == nil || *history[5].Note != outcome.Reason {
		t.Fatalf("creation or UNKNOWN event = %+v", history)
	}
}

func TestPurchasePaymentCompletionRollsBackAndReleases(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	journal := ledger.New(pool)
	budgets := budget.New(journal, clock.System{})
	in := purchasePaymentInput(t, pool)
	var created store.PurchasePayment
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		var err error
		created, err = store.CreatePurchasePayment(ctx, tx, in)
		if err != nil {
			return err
		}
		if err := budgets.Fund(ctx, tx, in.AgentID, in.Amount); err != nil {
			return err
		}
		return store.ApproveAndReserve(ctx, tx, budgets, created.ID, created.Version)
	})
	reserved := loadPurchasePayment(t, pool, created.ID)
	failure := store.PurchasePaymentCompletion{Event: payment.EventAbandon, Reason: "authorization expired"}

	runPaymentTx(t, db, func(tx pgx.Tx) error {
		// Fail the ledger insert after the release attempts to update counters.
		if _, err := tx.Exec(ctx, "ALTER TABLE journal_entries ADD CONSTRAINT reject_release CHECK (kind <> 'release')"); err != nil {
			return err
		}
		err := store.CompletePurchasePayment(ctx, tx, budgets, created.ID, reserved.State, reserved.Version, failure)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != "reject_release" {
			t.Fatalf("planted journal error = %v", err)
		}
		// Commit the outer transaction after handling the failure.
		_, err = tx.Exec(ctx, "ALTER TABLE journal_entries DROP CONSTRAINT reject_release")
		return err
	})
	afterFailure := loadPurchasePayment(t, pool, created.ID)
	if afterFailure.State != reserved.State || afterFailure.Version != reserved.Version || afterFailure.FailureReason != nil {
		t.Fatalf("failed release changed payment: %+v", afterFailure)
	}
	requirePurchaseBudget(t, pool, journal, in.AgentID, in.Amount, 0)
	requirePurchaseEvents(t, pool, created.ID, "created", payment.EventPolicyAllow, payment.EventReserve)

	runPaymentTx(t, db, func(tx pgx.Tx) error {
		return store.CompletePurchasePayment(ctx, tx, budgets, created.ID, reserved.State, reserved.Version, failure)
	})
	failed := loadPurchasePayment(t, pool, created.ID)
	if failed.State != payment.StateFailed || failed.Version != reserved.Version+1 ||
		failed.FailureReason == nil || *failed.FailureReason != failure.Reason || failed.SettledAt != nil {
		t.Fatalf("failed payment = %+v", failed)
	}
	requirePurchaseBudget(t, pool, journal, in.AgentID, 0, 0)
	requirePurchaseEvents(t, pool, created.ID, "created", payment.EventPolicyAllow, payment.EventReserve, payment.EventAbandon)
}

func TestPurchasePaymentDenialPersistsWithoutHold(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)
	db := store.New(pool)
	in := purchasePaymentInput(t, pool)
	var created store.PurchasePayment
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		var err error
		created, err = store.CreatePurchasePayment(ctx, tx, in)
		if err != nil {
			return err
		}
		return store.CompletePurchasePayment(ctx, tx, nil, created.ID, created.State, created.Version,
			store.PurchasePaymentCompletion{Event: payment.EventInsufficientBudget, Reason: "insufficient_budget"})
	})

	denied := loadPurchasePayment(t, pool, created.ID)
	if denied.State != payment.StateDenied || denied.Version != 2 || denied.Decision == nil || *denied.Decision != "deny" ||
		denied.DenialReason == nil || *denied.DenialReason != "insufficient_budget" || denied.FailureReason != nil {
		t.Fatalf("denied payment = %+v", denied)
	}
	requirePurchaseBudget(t, pool, ledger.New(pool), in.AgentID, 0, 0)
	requirePurchaseEvents(t, pool, created.ID, "created", payment.EventInsufficientBudget)
}

func purchasePaymentInput(t *testing.T, pool *pgxpool.Pool) store.NewPurchasePayment {
	t.Helper()
	in := store.NewPurchasePayment{
		IdempotencyKey: "test-purchase",
		Request:        json.RawMessage(`{"method":"GET"}`),
	}
	ctx := t.Context()
	if err := pool.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('Purchase test') RETURNING id").Scan(&in.AgentID); err != nil {
		t.Fatal(err)
	}
	const query = "SELECT id, price, network, asset, pay_to FROM services WHERE gateway_path = '/paid/market-data'"
	if err := pool.QueryRow(ctx, query).Scan(&in.ServiceID, &in.Amount, &in.Network, &in.Asset, &in.PayTo); err != nil {
		t.Fatal(err)
	}
	return in
}

func runPaymentTx(t *testing.T, db *store.Store, fn func(pgx.Tx) error) {
	t.Helper()
	if err := db.WithTx(t.Context(), fn); err != nil {
		t.Fatal(err)
	}
}

func requireStalePaymentWrite(t *testing.T, db *store.Store, fn func(pgx.Tx) error) {
	t.Helper()
	runPaymentTx(t, db, func(tx pgx.Tx) error {
		if err := fn(tx); !errors.Is(err, store.ErrStalePaymentState) {
			t.Fatalf("stale payment write = %v", err)
		}
		return nil
	})
}

func loadPurchasePayment(t *testing.T, pool *pgxpool.Pool, id string) store.PurchasePayment {
	t.Helper()
	p, err := store.GetPurchasePayment(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func requirePurchaseEvents(t *testing.T, pool *pgxpool.Pool, id string, want ...payment.Event) []store.PurchasePaymentEvent {
	t.Helper()
	events, err := store.ListPurchasePaymentEvents(t.Context(), pool, id)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]payment.Event, 0, len(events))
	for i, event := range events {
		got = append(got, event.Event)
		if event.PaymentID != id || (i > 0 && (event.FromState == nil || *event.FromState != events[i-1].ToState)) {
			t.Fatalf("unexpected event %d: %+v", i, event)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	return events
}

func requirePurchaseBudget(t *testing.T, pool *pgxpool.Pool, journal *ledger.Ledger, agentID string, wantReserved, wantSpent money.Amount) {
	t.Helper()
	ctx := t.Context()
	var reserved, spent money.Amount
	if err := pool.QueryRow(ctx, "SELECT reserved, spent FROM budgets WHERE agent_id = $1", agentID).Scan(&reserved, &spent); err != nil {
		t.Fatal(err)
	}
	reservedBalance, err := journal.Balance(ctx, "agent:"+agentID+":reserved")
	if err != nil {
		t.Fatal(err)
	}
	spentBalance, err := journal.Balance(ctx, "agent:"+agentID+":spent")
	if err != nil {
		t.Fatal(err)
	}
	if reserved != wantReserved || spent != wantSpent || reservedBalance != reserved || spentBalance != spent {
		t.Fatalf("reserved/spent = %d/%d, ledger = %d/%d, want %d/%d",
			reserved, spent, reservedBalance, spentBalance, wantReserved, wantSpent)
	}
}
