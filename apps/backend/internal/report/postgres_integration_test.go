//go:build integration

package report

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestDailyReportPostgresStoresRunAndMismatchesAtomically(t *testing.T) {
	ctx := t.Context()
	pool := storetest.MigratedDB(t)

	var agentID string
	if err := pool.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('daily report fixture') RETURNING id").Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	payer := common.Address{1}
	insertPayment := func(key string, at time.Time, nonce byte) string {
		t.Helper()
		const query = `INSERT INTO payments (agent_id, service_id, idempotency_key, state, request,
			amount, network, asset, pay_to, payer, nonce, signed_payload, valid_before, settled_at)
			SELECT $1, id, $2, 'SETTLED', '{}', price, network, asset, pay_to, $3, $4, '{}',
			       $5::timestamptz + interval '1 minute', $5
			FROM services WHERE gateway_path = '/paid/market-data' RETURNING payments.id`
		var id string
		n := [32]byte{nonce}
		if err := pool.QueryRow(ctx, query, agentID, key, payer.Hex(), n[:], at).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertPayment("previous-day", start.Add(-time.Microsecond), 1)
	first := insertPayment("at-start", start, 2)
	insertPayment("at-end", end, 3)

	repo := NewPostgres(pool)
	snapshot, err := repo.Load(ctx, start, end)
	if err != nil || len(snapshot.Payments) != 1 || snapshot.Payments[0].ID != first ||
		snapshot.Payments[0].Amount != 50_000 || !snapshot.Wallets[payer] || !snapshot.PayTos[snapshot.Payments[0].PayTo] {
		t.Fatalf("UTC payment snapshot = %+v, error = %v", snapshot, err)
	}

	const large = "1606938044258990275541962092341162602522202993782792835301376"
	result := Result{
		Day: start.Format(time.DateOnly), ConfirmedBlock: 295, FromBlock: 2, UntilBlock: 290,
		Totals:     []Totals{{PayTo: snapshot.Payments[0].PayTo.Hex(), LedgerAmount: "50000", ChainAmount: large}},
		Mismatches: []Mismatch{{Kind: "mismatch_amount", PaymentID: first, LedgerAmount: "50000", ChainAmount: large}},
	}
	id, err := repo.Save(ctx, result)
	if err != nil {
		t.Fatal(err)
	}
	var totals []Totals
	var got Mismatch
	var day string
	var count int
	if err := pool.QueryRow(ctx, `SELECT r.report_day::text, r.totals, r.mismatches, d.details
		FROM reconciliation_runs r JOIN reconciliation_results d ON d.run_id = r.id
		WHERE r.id = $1 AND d.payment_id = $2`, id, first).Scan(&day, &totals, &count, &got); err != nil {
		t.Fatal(err)
	}
	if day != result.Day || count != 1 || !reflect.DeepEqual(totals, result.Totals) || got != result.Mismatches[0] {
		raw, _ := json.Marshal(got)
		t.Fatalf("persisted report = %s, %+v, %d, %s", day, totals, count, raw)
	}
	result.Mismatches = append(result.Mismatches, Mismatch{Kind: "invalid fixture kind"})
	if _, err := repo.Save(ctx, result); err == nil {
		t.Fatal("invalid mismatch committed")
	}
	for _, table := range []string{"reconciliation_runs", "reconciliation_results"} {
		if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s", table)).Scan(&count); err != nil || count != 1 {
			t.Fatalf("rollback %s count=%d, err=%v", table, count, err)
		}
	}
}
