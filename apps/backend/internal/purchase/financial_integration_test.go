//go:build integration

package purchase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/audit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const marketDataID = "0193a0b1-1111-7000-8000-000000000001"

type fixtureGateway struct {
	clock        *clock.Fake
	nonce        atomic.Uint64
	prepares     atomic.Int64
	prepareErr   error
	submits      atomic.Int64
	signs        atomic.Int64
	beforeSubmit func()
	uncertain    bool
	signErr      error
	beforeSign   func()
	body         json.RawMessage
}

func (g *fixtureGateway) Prepare(_ context.Context, p Payment, _ json.RawMessage) (PreparedAuthorization, error) {
	g.prepares.Add(1)
	if g.prepareErr != nil {
		return PreparedAuthorization{}, g.prepareErr
	}
	now := g.clock.Now().Unix()
	var nonce [32]byte
	binary.BigEndian.PutUint64(nonce[:], g.nonce.Add(1))
	return PreparedAuthorization{Authorization: evm.Authorization{
		From: common.HexToAddress("0x0000000000000000000000000000000000000001"),
		To:   common.HexToAddress(p.PayTo), Value: p.Amount, ValidAfter: now - 1, ValidBefore: now + 180,
		Nonce: nonce,
	}}, nil
}

func (g *fixtureGateway) Sign(context.Context, Payment, PreparedAuthorization) (string, error) {
	g.signs.Add(1)
	if g.beforeSign != nil {
		g.beforeSign()
	}
	return "stub-authorization", g.signErr
}

func (g *fixtureGateway) PrepareSubmission(_ context.Context, p Payment, _ json.RawMessage, _ string) (func() (Outcome, error), error) {
	return func() (Outcome, error) {
		attempt := g.submits.Add(1)
		if g.beforeSubmit != nil {
			g.beforeSubmit()
		}
		if g.uncertain {
			return Outcome{State: StateUnknown, Payer: p.Payer}, context.DeadlineExceeded
		}
		hash := fmt.Sprintf("0x%064x", attempt)
		body := g.body
		if body == nil {
			body = json.RawMessage(`{"ticker":"ETH"}`)
		}
		return Outcome{State: StateSettled, Payer: p.Payer, TxHash: &hash,
			Response: &UpstreamResponse{Status: 200, Body: body}}, nil
	}, nil
}

type financialFixture struct {
	pool    *pgxpool.Pool
	gateway *fixtureGateway
	service *FinancialService
	writer  *FinancialPostgres
	keys    *idempotency.Repository
	agent   string
}

func newFinancialFixture(t *testing.T, topUp bool) *financialFixture {
	t.Helper()
	db := storetest.MigratedDB(t)
	c := clock.NewFake(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	g := &fixtureGateway{clock: c}
	b := budget.New(ledger.New(db), c)
	keys := idempotency.New(store.New(db), c)
	writer := NewFinancialPostgres(db, b, keys)
	service := NewFinancialService(writer, keys, NewPostgresRepository(db), catalog.NewPostgresRepository(db),
		g, c, rand.Reader)
	var agent string
	if err := db.QueryRow(t.Context(), "INSERT INTO agents (name) VALUES ('Purchase fixture') RETURNING id").Scan(&agent); err != nil {
		t.Fatal(err)
	}
	if topUp {
		if err := store.New(db).WithTx(t.Context(), func(tx pgx.Tx) error {
			return b.Fund(t.Context(), tx, agent, 1_000_000)
		}); err != nil {
			t.Fatal(err)
		}
	}
	fixture := &financialFixture{db, g, service, writer, keys, agent}
	enableFixturePolicy(fixture)
	return fixture
}

func TestPurchaseEventOrder(t *testing.T) {
	f := newFinancialFixture(t, true)
	p, first, replay, err := f.service.Create(t.Context(), f.agent, "event-order", Request{ServiceID: marketDataID})
	if err != nil || p.State != StateSettled || p.TxHash == nil || first == nil || replay {
		t.Fatalf("state=%s replay=%t err=%v", p.State, replay, err)
	}
	events, err := store.ListPurchasePaymentEvents(t.Context(), f.pool, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []payment.Event{"created", payment.EventPolicyAllow, payment.EventReserve, payment.EventSign, payment.EventSubmit, payment.EventSettleOK}
	if len(events) != len(want) {
		t.Fatalf("event count=%d, want %d", len(events), len(want))
	}
	for i, event := range events {
		if event.Event != want[i] {
			t.Errorf("event %d=%s, want %s", i, event.Event, want[i])
		}
	}
	var spent int64
	if err := f.pool.QueryRow(t.Context(), "SELECT spent FROM budgets WHERE agent_id = $1", f.agent).Scan(&spent); err != nil || spent != 50_000 {
		t.Fatalf("spent=%d err=%v", spent, err)
	}
	if got, err := audit.Check(t.Context(), f.pool); err != nil || len(got) != 0 {
		t.Fatalf("audit=%v err=%v", got, err)
	}
	assertFinancialOutbox(t, f, p.ID, "payment.settled")
}

func TestIdempotencyConcurrentSameKey(t *testing.T) {
	f := newFinancialFixture(t, true)
	atGateway, release := make(chan struct{}), make(chan struct{})
	f.gateway.beforeSubmit = func() {
		close(atGateway)
		<-release
	}
	var firstErr error
	var first Payment
	done := make(chan struct{})
	defer func() {
		if release != nil {
			close(release)
		}
	}()
	go func() {
		defer close(done)
		first, _, _, firstErr = f.service.Create(t.Context(), f.agent, "one", Request{ServiceID: marketDataID})
	}()
	select {
	case <-atGateway:
	case <-done:
		t.Fatalf("purchase failed before submit: %v", firstErr)
	case <-time.After(5 * time.Second):
		t.Fatal("purchase did not reach submit")
	}
	var wg sync.WaitGroup
	for range 49 {
		wg.Go(func() {
			_, _, _, err := f.service.Create(t.Context(), f.agent, "one", Request{ServiceID: marketDataID})
			if !errors.Is(err, ErrRequestInProgress) {
				t.Errorf("concurrent request err=%v", err)
			}
		})
	}
	wg.Wait()
	close(release)
	<-done
	release = nil
	p, _, replay, err := f.service.Create(t.Context(), f.agent, "one", Request{ServiceID: marketDataID})
	if firstErr != nil || err != nil || !replay || first.ID != p.ID || f.gateway.submits.Load() != 1 {
		t.Fatalf("original=%s/%v replay=%s/%v submits=%d", first.ID, firstErr, p.ID, err, f.gateway.submits.Load())
	}
}

func TestDefiniteFailureReleasesBudget(t *testing.T) {
	f := newFinancialFixture(t, true)
	f.gateway.signErr = permanentPurchaseError(errors.New("wallet signing failed"))
	p, _, _, err := f.service.Create(t.Context(), f.agent, "sign-failure", Request{ServiceID: marketDataID})
	if !errors.Is(err, ErrPaymentFailed) || p.State != StateFailed || f.gateway.submits.Load() != 0 {
		t.Fatalf("state=%s err=%v submits=%d", p.State, err, f.gateway.submits.Load())
	}
	var reserved, spent int64
	if err := f.pool.QueryRow(t.Context(), "SELECT reserved, spent FROM budgets WHERE agent_id = $1", f.agent).
		Scan(&reserved, &spent); err != nil || reserved != 0 || spent != 0 {
		t.Fatalf("reserved=%d spent=%d err=%v", reserved, spent, err)
	}
	if got, err := audit.Check(t.Context(), f.pool); err != nil || len(got) != 0 {
		t.Fatalf("audit=%v err=%v", got, err)
	}
	assertFinancialOutbox(t, f, p.ID, "payment.failed")
}

func TestLiveSubmissionLeasePreventsRecovery(t *testing.T) {
	f := newFinancialFixture(t, true)
	f.gateway.beforeSign = func() { f.gateway.clock.Advance(59 * time.Second) }
	f.gateway.beforeSubmit = func() {
		f.gateway.clock.Advance(2 * time.Second)
		if err := f.service.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	p, _, _, err := f.service.Create(t.Context(), f.agent, "live-lease", Request{ServiceID: marketDataID})
	if err != nil || p.State != StateSettled || f.gateway.submits.Load() != 1 {
		t.Fatalf("state=%s submits=%d err=%v", p.State, f.gateway.submits.Load(), err)
	}
}

func TestSettledPurchaseLedgerPreservesOpaqueJSONResponse(t *testing.T) {
	f := newFinancialFixture(t, true)
	f.gateway.body = json.RawMessage(`{"value":"\u0000"}`)
	p, result, _, err := f.service.Create(t.Context(), f.agent, "literal-json", Request{ServiceID: marketDataID})
	if err != nil || p.State != StateSettled || result == nil || string(result.Body) != string(f.gateway.body) {
		t.Fatalf("state=%s result=%+v err=%v", p.State, result, err)
	}
}

func TestFinancialCutoverPreventsLegacyWrites(t *testing.T) {
	f := newFinancialFixture(t, true)
	_, err := f.pool.Exec(t.Context(), "INSERT INTO purchase_requests DEFAULT VALUES")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55000" {
		t.Fatalf("legacy insert failed with %v, want cutover error", err)
	}
}

func TestUnknownBlocksNewPaymentForKey(t *testing.T) {
	f := newFinancialFixture(t, true)
	f.gateway.uncertain = true
	req := Request{ServiceID: marketDataID}
	first, _, _, err := f.service.Create(t.Context(), f.agent, "unknown", req)
	if err != nil || first.State != StateUnknown {
		t.Fatalf("state=%s err=%v", first.State, err)
	}
	f.gateway.clock.Advance(2 * time.Minute)
	p, _, replay, err := f.service.Create(t.Context(), f.agent, "unknown", req)
	if err != nil || p.ID != first.ID || !replay || p.State != StateUnknown || f.gateway.submits.Load() != 1 {
		t.Fatalf("state=%s replay=%t err=%v submits=%d", p.State, replay, err, f.gateway.submits.Load())
	}
	if got, err := audit.Check(t.Context(), f.pool); err != nil || len(got) != 0 {
		t.Fatalf("audit=%v err=%v", got, err)
	}
	assertFinancialOutbox(t, f, first.ID, "payment.unknown")
}

func TestStartupRecoverySweep(t *testing.T) {
	f := newFinancialFixture(t, true)
	ctx := t.Context()
	req := Request{ServiceID: marketDataID}
	canonical, err := canonicalRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(append([]byte("POST/v1/purchases"), canonical...))
	prepare := func(key string, submitted bool) string {
		t.Helper()
		claim, err := f.keys.Begin(ctx, f.agent, key, hash)
		if err != nil {
			t.Fatal(err)
		}
		row, err := f.service.start(ctx, f.agent, key, claim.LeaseToken, req, canonical)
		if err != nil {
			t.Fatal(err)
		}
		row, err = f.writer.ReservePayment(ctx, row)
		if err != nil {
			t.Fatal(err)
		}
		prep, err := f.gateway.Prepare(ctx, row.Payment, row.Request)
		if err != nil {
			t.Fatal(err)
		}
		row, err = f.writer.SavePreparation(ctx, row, prep)
		if err != nil {
			t.Fatal(err)
		}
		row, err = f.writer.SaveSignature(ctx, row, "already-signed")
		if err != nil {
			t.Fatal(err)
		}
		if submitted {
			row, err = f.writer.MarkSubmitted(ctx, row, key, claim.LeaseToken)
			if err != nil {
				t.Fatal(err)
			}
		}
		return row.ID
	}
	signedID, submittedID := prepare("signed", false), prepare("submitted", true)
	if err := f.service.Recover(ctx); err != nil || f.gateway.submits.Load() != 0 {
		t.Fatalf("live leases recovered: submits=%d err=%v", f.gateway.submits.Load(), err)
	}
	f.gateway.clock.Advance(61 * time.Second)
	if err := f.service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]State{signedID: StateSettled, submittedID: StateUnknown} {
		p, _, err := f.service.Get(ctx, f.agent, id)
		if err != nil || p.State != want {
			t.Errorf("payment %s=%s err=%v, want %s", id, p.State, err, want)
		}
	}
	if f.gateway.signs.Load() != 0 || f.gateway.submits.Load() != 1 {
		t.Fatalf("recovery signs=%d submits=%d", f.gateway.signs.Load(), f.gateway.submits.Load())
	}
}

func TestPurchaseRecoversReservedHoldAfterProbeTimeout(t *testing.T) {
	f := newFinancialFixture(t, true)
	ctx := t.Context()
	f.gateway.prepareErr = context.DeadlineExceeded
	req := Request{ServiceID: marketDataID}
	if _, _, _, err := f.service.Create(ctx, f.agent, "probe-timeout", req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first purchase = %v, want timeout", err)
	}
	row, err := store.GetPurchasePaymentByKey(ctx, f.pool, f.agent, "purchase/probe-timeout")
	if err != nil || row.State != payment.StateReserved || row.Nonce != nil {
		t.Fatalf("purchase after probe timeout = %+v, err %v", row, err)
	}
	if f.gateway.signs.Load() != 0 || f.gateway.submits.Load() != 0 {
		t.Fatal("timed-out probe reached signing or submission")
	}
	f.gateway.prepareErr = nil
	f.gateway.clock.Advance(time.Minute + time.Second)
	p, _, replay, err := f.service.Create(ctx, f.agent, "probe-timeout", req)
	if err != nil || !replay || p.State != StateSettled || p.ID != row.ID || f.gateway.submits.Load() != 1 {
		t.Fatalf("recovered purchase = %+v, replay=%v, submits=%d, err=%v", p, replay, f.gateway.submits.Load(), err)
	}
	var reservations int
	if err := f.pool.QueryRow(ctx, "SELECT count(*) FROM journal_entries WHERE payment_id = $1 AND kind = 'reserve'", row.ID).
		Scan(&reservations); err != nil || reservations != 1 {
		t.Fatalf("reservation entries=%d, err=%v", reservations, err)
	}
	if violations, err := audit.Check(ctx, f.pool); err != nil || len(violations) != 0 {
		t.Fatalf("audit=%v err=%v", violations, err)
	}
}

func assertFinancialOutbox(t *testing.T, f *financialFixture, paymentID, expected string) {
	t.Helper()
	var types string
	var valid bool
	err := f.pool.QueryRow(t.Context(), `
SELECT COALESCE(string_agg(type, ',' ORDER BY type), ''),
       COALESCE(bool_and(payload->>'event_id' = id::text AND payload->>'payment_id' = payment_id::text), false)
FROM outbox_events WHERE payment_id = $1`, paymentID).Scan(&types, &valid)
	if err != nil || types != expected || !valid {
		t.Fatalf("purchase outbox types = %q, valid payload = %t, err = %v, want %s", types, valid, err, expected)
	}
}
