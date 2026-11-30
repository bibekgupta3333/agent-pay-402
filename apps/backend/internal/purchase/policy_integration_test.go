//go:build integration

package purchase

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/audit"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

func TestPolicyDeniedWritesNoLedger(t *testing.T) {
	f := newFinancialFixture(t, true)
	limit := money.Amount(49_999)
	if _, err := policyapi.Replace(t.Context(), f.pool, f.agent, policy.Policy{PerPurchaseMax: &limit}, f.gateway.clock.Now()); err != nil {
		t.Fatal(err)
	}
	denied := verifyPolicyDenial(t, f, "per_tx_max")
	assertFinancialOutbox(t, f, denied.ID, "payment.denied")
}

func TestPausedAgentDenied(t *testing.T) {
	f := newFinancialFixture(t, true)
	if _, err := f.pool.Exec(t.Context(), "UPDATE agents SET status = 'paused' WHERE id = $1", f.agent); err != nil {
		t.Fatal(err)
	}
	f.gateway.prepareErr = context.DeadlineExceeded
	deniedPayment := verifyPolicyDenial(t, f, "agent_paused")

	if _, err := f.pool.Exec(t.Context(), "UPDATE agents SET status = 'active' WHERE id = $1", f.agent); err != nil {
		t.Fatal(err)
	}
	f.gateway.prepareErr = nil
	req := Request{ServiceID: marketDataID}
	replayed, _, replay, err := f.service.Create(t.Context(), f.agent, "policy", req)
	var denied PolicyDeniedError
	if !replay || replayed.ID != deniedPayment.ID || !errors.As(err, &denied) || denied.Reason != "agent_paused" {
		t.Fatalf("after resuming: payment=%s, replay=%v, err=%v", replayed.ID, replay, err)
	}
	if f.gateway.prepares.Load() != 0 {
		t.Fatal("denial replay probed the gateway")
	}
	fresh, _, replay, err := f.service.Create(t.Context(), f.agent, "after-resume", req)
	if err != nil || replay || fresh.State != StateSettled {
		t.Fatalf("fresh purchase after resuming: state=%s, replay=%v, err=%v", fresh.State, replay, err)
	}
}

func verifyPolicyDenial(t *testing.T, f *financialFixture, reason string) Payment {
	t.Helper()
	req := Request{ServiceID: marketDataID}
	original, _, _, err := f.service.Create(t.Context(), f.agent, "policy", req)
	var denied PolicyDeniedError
	if !errors.As(err, &denied) || denied.Reason != reason || original.State != StateDenied {
		t.Fatalf("state=%s denial=%+v err=%v", original.State, denied, err)
	}
	again, _, replay, err := f.service.Create(t.Context(), f.agent, "policy", req)
	if !errors.As(err, &denied) || denied.Reason != reason || again.ID != original.ID || !replay {
		t.Fatalf("id=%s denial=%+v replay=%t err=%v", again.ID, denied, replay, err)
	}
	var journalRows int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM journal_entries WHERE payment_id = $1", original.ID).
		Scan(&journalRows); err != nil || journalRows != 0 {
		t.Fatalf("journal entries=%d err=%v", journalRows, err)
	}
	if f.gateway.prepares.Load() != 0 || f.gateway.signs.Load() != 0 || f.gateway.submits.Load() != 0 {
		t.Fatal("denied payment reached the gateway or signer")
	}
	if got, err := audit.Check(t.Context(), f.pool); err != nil || len(got) != 0 {
		t.Fatalf("audit=%v err=%v", got, err)
	}
	return original
}

func TestAgentsIsolated(t *testing.T) {
	f := newFinancialFixture(t, true)
	ctx := t.Context()
	var active, paused string
	if err := f.pool.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('Another buyer') RETURNING id").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, "INSERT INTO agents (name, status) VALUES ('Paused buyer','paused') RETURNING id").Scan(&paused); err != nil {
		t.Fatal(err)
	}
	if err := store.New(f.pool).WithTx(ctx, func(tx pgx.Tx) error {
		if err := f.writer.budgets.Fund(ctx, tx, active, 50_000); err != nil {
			return err
		}
		return f.writer.budgets.Fund(ctx, tx, paused, 50_000)
	}); err != nil {
		t.Fatal(err)
	}
	agents := []string{f.agent, active, paused}
	results := make([]Payment, len(agents))
	resultErrors := make([]error, len(agents))
	var wg sync.WaitGroup
	for i, id := range agents {
		wg.Go(func() {
			results[i], _, _, resultErrors[i] = f.service.Create(ctx, id, "same-key", Request{ServiceID: marketDataID})
		})
	}
	wg.Wait()
	for i, want := range []State{StateSettled, StateSettled, StateDenied} {
		if results[i].State != want {
			t.Fatalf("agent %d state=%s want=%s err=%v", i, results[i].State, want, resultErrors[i])
		}
		for j, id := range agents {
			if i == j {
				continue
			}
			if _, _, err := f.service.Get(ctx, id, results[i].ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("agent %d can read agent %d's payment: %v", j, i, err)
			}
		}
	}
	if got, err := audit.Check(ctx, f.pool); err != nil || len(got) != 0 {
		t.Fatalf("audit=%v err=%v", got, err)
	}
}

func enableFixturePolicy(f *financialFixture) {
	f.writer.WithPolicy(func(ctx context.Context, tx pgx.Tx, id string, amount money.Amount) (policy.Decision, error) {
		return policyapi.Evaluate(ctx, tx, id, amount, f.gateway.clock.Now())
	})
}
