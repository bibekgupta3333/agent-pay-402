//go:build integration

package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policyapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

func TestAdminAgentDetailProjectsBudgetPolicyAndRecentPayments(t *testing.T) {
	svc, pool, clk := newTestService(t, nil)
	ctx := t.Context()
	owner, err := svc.Create(ctx, "Projection owner")
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	other, err := svc.Create(ctx, "Projection neighbor")
	if err != nil {
		t.Fatal(err)
	}
	h := router(t, svc, new(bytes.Buffer))
	path := "/v1/admin/agents/" + owner.Agent.ID
	readDetail := func(path string) DetailJSON {
		t.Helper()
		rec := do(h, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
		}
		var detail DetailJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		return detail
	}
	empty := readDetail(path)
	if empty.AgentJSON != View(owner.Agent) || empty.Budget != (BudgetJSON{}) ||
		empty.Policy != (policy.Policy{}) || empty.RecentPayments == nil || len(empty.RecentPayments) != 0 {
		t.Fatalf("empty detail = %+v", empty)
	}

	budgets := budget.New(ledger.New(pool), clk)
	const funding, capPerPurchase, capDaily money.Amount = 400_000, 60_000, 200_000
	perPurchase, daily := capPerPurchase, capDaily
	var input store.NewPurchasePayment
	input.Request = json.RawMessage(`{"payload":"private request body"}`)
	if err := pool.QueryRow(ctx, `SELECT id, price, network, asset, pay_to FROM services
		WHERE gateway_path = '/paid/market-data'`).Scan(&input.ServiceID, &input.Amount, &input.Network, &input.Asset, &input.PayTo); err != nil {
		t.Fatal(err)
	}
	at := clk.Now().UTC()
	paymentID := func(i int) string { return fmt.Sprintf("0193a0d0-0000-7000-8000-%012x", i+1) }
	settle := func(tx pgx.Tx, row store.PurchasePayment) error {
		if err := store.ApproveAndReserve(ctx, tx, budgets, row.ID, row.Version); err != nil {
			return err
		}
		auth := store.PurchaseAuthorization{
			Payer: owner.Agent.WalletAddress, Nonce: [32]byte{1},
			ValidAfter: at, ValidBefore: at.Add(time.Minute),
		}
		if err := store.PreparePurchasePayment(ctx, tx, row.ID, row.Version+2, auth); err != nil {
			return err
		}
		if err := store.MarkPurchasePaymentSigned(ctx, tx, row.ID, row.Version+3, store.SignedPurchasePayment{
			PurchaseAuthorization: auth, Payload: "c2lnbmVk",
		}); err != nil {
			return err
		}
		if _, err := store.Transition(ctx, tx, row.ID, payment.StateSigned, row.Version+4, payment.EventSubmit); err != nil {
			return err
		}
		return store.CompletePurchasePayment(ctx, tx, budgets, row.ID, payment.StateSubmitted, row.Version+5,
			store.PurchasePaymentCompletion{Event: payment.EventSettleOK,
				TxHash: "0xabababababababababababababababababababababababababababababababab"})
	}
	err = store.New(pool).WithTx(ctx, func(tx pgx.Tx) error {
		if err := budgets.Fund(ctx, tx, owner.Agent.ID, funding); err != nil {
			return err
		}
		if _, err := policyapi.Replace(ctx, tx, owner.Agent.ID, policy.Policy{
			PerPurchaseMax: &perPurchase, DailyLimit: &daily,
		}, at); err != nil {
			return err
		}
		for i := 0; i < 23; i++ {
			input.ID, input.AgentID = paymentID(i), owner.Agent.ID
			input.IdempotencyKey = fmt.Sprintf("projection-%d", i)
			createdAt := at
			switch i {
			case 0:
				createdAt = at.Add(time.Second)
			case 22:
				input.AgentID = other.Agent.ID
				createdAt = at.Add(time.Hour)
			}
			row, err := store.CreatePurchasePayment(ctx, tx, input)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE payments SET created_at = $2 WHERE id = $1", row.ID, createdAt); err != nil {
				return err
			}
			switch i {
			case 0:
				err = store.CompletePurchasePayment(ctx, tx, nil, row.ID, row.State, row.Version,
					store.PurchasePaymentCompletion{Event: payment.EventPolicyDeny, Reason: "daily_limit"})
			case 20:
				err = settle(tx, row)
			case 21:
				err = store.ApproveAndReserve(ctx, tx, budgets, row.ID, row.Version)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	got := readDetail(path)
	if got.AgentJSON != View(owner.Agent) ||
		got.Budget != (BudgetJSON{Limit: funding, Reserved: input.Amount, Spent: input.Amount, Available: funding - 2*input.Amount}) ||
		got.Policy.PerPurchaseMax == nil || *got.Policy.PerPurchaseMax != capPerPurchase ||
		got.Policy.DailyLimit == nil || *got.Policy.DailyLimit != capDaily {
		t.Fatalf("agent, budget, or policy = %+v", got)
	}
	if len(got.RecentPayments) != recentPaymentLimit {
		t.Fatalf("recent payments = %d, want %d", len(got.RecentPayments), recentPaymentLimit)
	}
	for i, summary := range got.RecentPayments {
		wantID, wantTime := paymentID(22-i), at
		if i == 0 {
			wantID, wantTime = paymentID(0), at.Add(time.Second)
		}
		if summary.ID != wantID || summary.AgentID != owner.Agent.ID || summary.ServiceID != input.ServiceID ||
			summary.Amount != input.Amount || !summary.CreatedAt.Equal(wantTime) {
			t.Fatalf("summary %d = %+v, want %s for that agent at %v", i, summary, wantID, wantTime)
		}
	}
	first, second, third := got.RecentPayments[0], got.RecentPayments[1], got.RecentPayments[2]
	if first.State != payment.StateDenied || first.DenialReason == nil || *first.DenialReason != "daily_limit" ||
		second.State != payment.StateReserved || second.DenialReason != nil || third.State != payment.StateSettled {
		t.Fatalf("unexpected latest states and denial metadata: %+v %+v %+v", first, second, third)
	}

	wire := do(h, http.MethodGet, path, "")
	var raw struct {
		Budget         map[string]string            `json:"budget"`
		RecentPayments []map[string]json.RawMessage `json:"recent_payments"`
	}
	if wire.Code != http.StatusOK || json.Unmarshal(wire.Body.Bytes(), &raw) != nil ||
		len(raw.Budget) != 4 || raw.Budget["limit"] != "400000" || raw.Budget["spent"] != "50000" ||
		raw.Budget["reserved"] != "50000" || raw.Budget["available"] != "300000" ||
		len(raw.RecentPayments) != recentPaymentLimit || len(raw.RecentPayments[0]) != 7 {
		t.Fatalf("unexpected detail wire shape: %s", wire.Body)
	}

	patch := do(h, http.MethodPatch, path, `{"status":"paused"}`, "If-Match", "1")
	assertMinimalAgent := func(body []byte, wantID string) {
		t.Helper()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil || len(fields) != 7 ||
			string(fields["id"]) != fmt.Sprintf("%q", wantID) {
			t.Fatalf("expected minimal agent %s, got %s (%v)", wantID, body, err)
		}
	}
	if patch.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %s", patch.Code, patch.Body)
	}
	assertMinimalAgent(patch.Body.Bytes(), owner.Agent.ID)
	if refreshed := readDetail(path); refreshed.Status != StatusPaused || refreshed.Version != 2 || refreshed.Budget != got.Budget {
		t.Fatalf("detail after PATCH = %+v", refreshed)
	}

	list := func(query string, wantID string) *string {
		t.Helper()
		rec := do(h, http.MethodGet, "/v1/admin/agents"+query, "")
		var page struct {
			Data       []json.RawMessage `json:"data"`
			NextCursor *string           `json:"next_cursor"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Data) != 1 {
			t.Fatalf("list = %d %s", rec.Code, rec.Body)
		}
		assertMinimalAgent(page.Data[0], wantID)
		return page.NextCursor
	}
	next := list("?limit=1", other.Agent.ID)
	if next == nil {
		t.Fatal("first list page has no cursor")
	}
	if next := list("?limit=1&cursor="+*next, owner.Agent.ID); next != nil {
		t.Fatalf("last list page has a cursor: %q", *next)
	}
	missing := do(h, http.MethodGet, "/v1/admin/agents/0193a0d0-0000-7000-8000-000000000099", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing agent = %d %s", missing.Code, missing.Body)
	}
}
