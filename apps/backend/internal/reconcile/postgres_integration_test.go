//go:build integration

package reconcile_test

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/audit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

type postgresFixture struct {
	pool    *pgxpool.Pool
	db      *store.Store
	budgets *budget.Repository
	repo    *reconcile.PostgresRepository
	clock   *clock.Fake
}

func newPostgresFixture(t *testing.T) postgresFixture {
	t.Helper()
	pool := storetest.MigratedDB(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0).UTC())
	budgets := budget.New(ledger.New(pool), clk)
	return postgresFixture{pool, store.New(pool), budgets, reconcile.NewPostgresRepository(pool, budgets), clk}
}

func (f postgresFixture) unknown(t *testing.T, key string, nonceByte byte, hash common.Hash, supported bool) store.PurchasePayment {
	t.Helper()
	ctx := t.Context()
	in := store.NewPurchasePayment{IdempotencyKey: key, Request: json.RawMessage(`{"method":"GET"}`)}
	if err := f.pool.QueryRow(ctx, "INSERT INTO agents (name) VALUES ($1) RETURNING id", key).Scan(&in.AgentID); err != nil {
		t.Fatal(err)
	}
	const service = `SELECT id, price, network, asset, pay_to FROM services WHERE gateway_path = '/paid/market-data'`
	if err := f.pool.QueryRow(ctx, service).Scan(&in.ServiceID, &in.Amount, &in.Network, &in.Asset, &in.PayTo); err != nil {
		t.Fatal(err)
	}
	if !supported {
		in.Network = "eip155:1"
	}
	auth := store.PurchaseAuthorization{
		Payer: payer.Hex(), Nonce: [32]byte{nonceByte},
		ValidAfter: f.clock.Now().Add(-time.Minute), ValidBefore: f.clock.Now(),
	}
	if err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
		row, err := store.CreatePurchasePayment(ctx, tx, in)
		if err != nil {
			return err
		}
		if err := f.budgets.Fund(ctx, tx, in.AgentID, in.Amount); err != nil {
			return err
		}
		if err := store.ApproveAndReserve(ctx, tx, f.budgets, row.ID, row.Version); err != nil {
			return err
		}
		reserved, err := store.GetPurchasePayment(ctx, tx, row.ID)
		if err != nil {
			return err
		}
		if err := store.PreparePurchasePayment(ctx, tx, row.ID, reserved.Version, auth); err != nil {
			return err
		}
		if err := store.MarkPurchasePaymentSigned(ctx, tx, row.ID, reserved.Version+1, store.SignedPurchasePayment{
			PurchaseAuthorization: auth, Payload: "c2lnbmVk",
		}); err != nil {
			return err
		}
		if _, err := store.Transition(ctx, tx, row.ID, payment.StateSigned, reserved.Version+2, payment.EventSubmit); err != nil {
			return err
		}
		outcome := store.PurchasePaymentUnknown{Reason: "lost response"}
		if hash != (common.Hash{}) {
			outcome.TxHash = hash.Hex()
		}
		return store.MarkPurchasePaymentUnknown(ctx, tx, row.ID, reserved.Version+3, outcome)
	}); err != nil {
		t.Fatal(err)
	}
	row, err := store.GetPurchasePaymentByKey(ctx, f.pool, in.AgentID, key)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestPostgresReconcileDueAndTerminal(t *testing.T) {
	f := newPostgresFixture(t)
	ctx, now := t.Context(), f.clock.Now()
	stored, settled := common.Hash{0x11}, common.Hash{0x22}
	toSettle := f.unknown(t, "settle", 1, stored, true)
	toFail := f.unknown(t, "expire", 2, common.Hash{}, true)
	f.unknown(t, "other-chain", 3, common.Hash{}, false)
	const upstream = `{"status":200,"body":{"ok":true}}`
	if _, err := f.pool.Exec(ctx, `UPDATE payments SET submitted_block_hint = 30, upstream_response = $2 WHERE id = $1`, toSettle.ID, upstream); err != nil {
		t.Fatal(err)
	}

	// An RPC failure records retry metadata, keeps the hold, and fences a stale worker.
	retryAt := now.Add(10 * time.Second)
	retry := reconcile.Result{CheckedAt: now, NextCheckAt: retryAt, ReadError: errors.New("fixture unavailable")}
	if err := f.repo.Apply(ctx, toSettle.ID, int64(toSettle.Version), retry); err != nil {
		t.Fatal(err)
	}
	stale := reconcile.Result{CheckedAt: now, Event: payment.EventChainExpiredUnused, AuthState: new(false)}
	if err := f.repo.Apply(ctx, toSettle.ID, int64(toSettle.Version), stale); err != nil {
		t.Fatal(err)
	}
	f.requirePayment(t, toSettle, payment.StateUnknown, 1, 1, "")

	due, err := f.repo.LoadDue(ctx, now, 100)
	if err != nil || len(due) != 1 || due[0].ID != toFail.ID {
		t.Fatalf("due before retry = %+v, %v", due, err)
	}
	twoDue, err := f.repo.LoadDue(ctx, retryAt, 100)
	if err != nil || len(twoDue) != 2 || twoDue[0].ID != toFail.ID || twoDue[1].ID != toSettle.ID {
		t.Fatalf("due at retry = %+v, %v", twoDue, err)
	}
	limited, err := f.repo.LoadDue(ctx, retryAt, 1)
	if err != nil || len(limited) != 1 || limited[0].ID != toFail.ID {
		t.Fatalf("due limited = %+v, %v", limited, err)
	}
	candidate := twoDue[1]
	if candidate.Version != int64(toSettle.Version+1) || candidate.Payer != payer || candidate.Nonce != ([32]byte{1}) ||
		candidate.StoredTxHash != stored.Hex() || !candidate.ValidBefore.Equal(now) ||
		candidate.LogFromBlock == nil || *candidate.LogFromBlock != 30 {
		t.Fatalf("loaded authorization = %+v", candidate)
	}

	// No public RPC. The fake reports unused at the exact expiry block.
	expiredChain := &fakeChain{t: t, block: reconcile.Block{Number: 42, Timestamp: now}, wantRow: due[0]}
	if err := reconcile.NewService(f.repo, expiredChain, f.clock, nil).PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	f.requirePayment(t, toFail, payment.StateFailed, 1, 1, payment.EventChainExpiredUnused)
	f.requireOutbox(t, toFail.ID, "payment.failed,payment.unknown")

	// Two workers can read the same row. Only one may post a terminal journal entry.
	settlement := reconcile.Result{CheckedAt: retryAt, Event: payment.EventChainUsed, AuthState: new(true), TxHash: settled}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = f.repo.Apply(ctx, candidate.ID, candidate.Version, settlement) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	row := f.requirePayment(t, toSettle, payment.StateSettled, 2, 2, payment.EventChainUsed)
	f.requireOutbox(t, toSettle.ID, "payment.settled,payment.unknown")
	if row.TxHash == nil || *row.TxHash != settled.Hex() || string(row.UpstreamResponse) != upstream {
		t.Fatalf("settled payment did not keep the expected evidence and response: %+v", row)
	}
	if due, err := f.repo.LoadDue(ctx, retryAt.Add(time.Hour), 100); err != nil || len(due) != 0 {
		t.Fatalf("due after terminal writes = %+v, %v", due, err)
	}
	f.requireCleanAudit(t)
}

func TestPostgresReconcileRollsBackTerminalWrites(t *testing.T) {
	f := newPostgresFixture(t)
	ctx := t.Context()
	row := f.unknown(t, "rollback", 4, common.Hash{}, true)
	// Fail the journal insert after the M2 store has written the payment event
	// and the budget repository has adjusted the counters.
	if _, err := f.pool.Exec(ctx, `ALTER TABLE journal_entries ADD CONSTRAINT fixture_no_settle CHECK (kind <> 'settle')`); err != nil {
		t.Fatal(err)
	}
	result := reconcile.Result{
		CheckedAt: f.clock.Now(), Event: payment.EventChainUsed, AuthState: new(true), TxHash: common.Hash{0x33},
	}
	var pgErr *pgconn.PgError
	if err := f.repo.Apply(ctx, row.ID, int64(row.Version), result); !errors.As(err, &pgErr) || pgErr.ConstraintName != "fixture_no_settle" {
		t.Fatalf("wanted planted journal failure, got %v", err)
	}
	f.requirePayment(t, row, payment.StateUnknown, 0, 0, "")
	f.requireOutbox(t, row.ID, "payment.unknown")
	f.requireCleanAudit(t)
	if _, err := f.pool.Exec(ctx, `ALTER TABLE journal_entries DROP CONSTRAINT fixture_no_settle`); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Apply(ctx, row.ID, int64(row.Version), result); err != nil {
		t.Fatal(err)
	}
	f.requirePayment(t, row, payment.StateSettled, 1, 1, payment.EventChainUsed)
	f.requireOutbox(t, row.ID, "payment.settled,payment.unknown")
	f.requireCleanAudit(t)
}

func (f postgresFixture) requirePayment(t *testing.T, initial store.PurchasePayment, state payment.State, versionDelta, attempts int, event payment.Event) store.PurchasePayment {
	t.Helper()
	ctx := t.Context()
	row, err := store.GetPurchasePayment(ctx, f.pool, initial.ID)
	if err != nil || row.State != state || row.Version != initial.Version+versionDelta {
		t.Fatalf("stored payment = %+v, %v", row, err)
	}
	var gotAttempts int
	var checkedAt, nextAt *time.Time
	var authState *bool
	var readError *string
	const meta = `SELECT recon_attempts, recon_last_checked_at, recon_next_check_at, recon_auth_state, recon_last_error FROM payments WHERE id = $1`
	if err := f.pool.QueryRow(ctx, meta, row.ID).Scan(&gotAttempts, &checkedAt, &nextAt, &authState, &readError); err != nil {
		t.Fatal(err)
	}
	if gotAttempts != attempts || (checkedAt != nil) != (attempts > 0) {
		t.Fatalf("attempt count/time = %d/%v, want %d", gotAttempts, checkedAt, attempts)
	}
	switch {
	case state == payment.StateUnknown && attempts > 0:
		if nextAt == nil || !nextAt.Equal(f.clock.Now().Add(10*time.Second)) || readError == nil || *readError != "fixture unavailable" || authState != nil {
			t.Fatalf("incorrect retry metadata: next=%v auth=%v error=%v", nextAt, authState, readError)
		}
	case event != "":
		if nextAt != nil || readError != nil || authState == nil || *authState != (state == payment.StateSettled) {
			t.Fatalf("incorrect terminal metadata: next=%v auth=%v error=%v", nextAt, authState, readError)
		}
	}

	history, err := store.ListPurchasePaymentEvents(ctx, f.pool, row.ID)
	var events []payment.Event
	for _, entry := range history {
		events = append(events, entry.Event)
	}
	want := []payment.Event{"created", payment.EventPolicyAllow, payment.EventReserve, payment.EventSign, payment.EventSubmit, payment.EventOutcomeUnknown}
	if event != "" {
		want = append(want, event)
	}
	if err != nil || !slices.Equal(events, want) {
		t.Fatalf("history = %v, %v, want %v", events, err, want)
	}
	var reserved, spent money.Amount
	if err := f.pool.QueryRow(ctx, `SELECT reserved, spent FROM budgets WHERE agent_id = $1`, row.AgentID).Scan(&reserved, &spent); err != nil {
		t.Fatal(err)
	}
	var wantReserved, wantSpent money.Amount
	switch state {
	case payment.StateUnknown:
		wantReserved = row.Amount
	case payment.StateSettled:
		wantSpent = row.Amount
	}
	if reserved != wantReserved || spent != wantSpent {
		t.Fatalf("budget = %d/%d, want %d/%d", reserved, spent, wantReserved, wantSpent)
	}
	return row
}

func (f postgresFixture) requireCleanAudit(t *testing.T) {
	t.Helper()
	if violations, err := audit.Check(t.Context(), f.pool); err != nil || len(violations) != 0 {
		t.Fatalf("audit = %v, %v", violations, err)
	}
}

func (f postgresFixture) requireOutbox(t *testing.T, id, expected string) {
	t.Helper()
	var types string
	err := f.pool.QueryRow(t.Context(), `
SELECT COALESCE(string_agg(type, ',' ORDER BY type), '') FROM outbox_events WHERE payment_id = $1`, id).Scan(&types)
	if err != nil || types != expected {
		t.Fatalf("reconciliation outbox = %q, %v, want %q", types, err, expected)
	}
}
