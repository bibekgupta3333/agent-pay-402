//go:build integration

package ledger_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const (
	testMerchantID = "0193a0b0-0000-7000-8000-000000000001" // Seeded by migration 0002.
	testSaleID     = "0193a0b0-0000-7000-8000-000000000002"
	revenueAccount = "merchant:" + testMerchantID + ":revenue"
	inboundAccount = "chain:inbound"
)

func TestLedgerPostAndBalance(t *testing.T) {
	pool := storetest.MigratedDB(t)
	ctx := t.Context()
	db := store.New(pool)
	journal := ledger.New(pool)
	sale, err := ledger.RevenueEntry(testSaleID, testMerchantID, 50_000)
	if err != nil {
		t.Fatal(err)
	}

	requireBalance(t, journal, revenueAccount, 0)
	if _, err := journal.Balance(ctx, "missing:account"); !errors.Is(err, ledger.ErrAccountNotFound) {
		t.Fatalf("missing account: got %v, want %v", err, ledger.ErrAccountNotFound)
	}

	var saleID int64
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		saleID, err = journal.Post(ctx, tx, sale)
		if err == nil {
			requireBalance(t, journal, revenueAccount, 0)
		}
		return err
	}); err != nil {
		t.Fatalf("post sale: %v", err)
	}
	requireBalance(t, journal, inboundAccount, -50_000)
	requireBalance(t, journal, revenueAccount, 50_000)

	reversal, err := ledger.ReversalEntry(saleID, sale)
	if err != nil {
		t.Fatal(err)
	}
	var reversalID int64
	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		reversalID, err = journal.Post(ctx, tx, reversal)
		return err
	}); err != nil {
		t.Fatalf("post reversal: %v", err)
	}
	requireBalance(t, journal, inboundAccount, 0)
	requireBalance(t, journal, revenueAccount, 0)

	var originalKind, reversalKind, originalSale, reversalSale string
	var originalPayment *string
	var originalReverses *int64
	var reverses int64
	err = pool.QueryRow(ctx, `
SELECT original.kind, original.payment_id::text, original.sale_id::text,
       original.reverses, reversal.kind, reversal.sale_id::text, reversal.reverses
FROM journal_entries original JOIN journal_entries reversal ON reversal.reverses = original.id
WHERE original.id = $1 AND reversal.id = $2`, saleID, reversalID).
		Scan(&originalKind, &originalPayment, &originalSale, &originalReverses, &reversalKind, &reversalSale, &reverses)
	if err != nil {
		t.Fatalf("load journal entries: %v", err)
	}
	if originalKind != "sale" || reversalKind != "reversal" || originalSale != testSaleID ||
		reversalSale != testSaleID || originalPayment != nil || originalReverses != nil || reverses != saleID {
		t.Fatalf("incorrect journal metadata for sale %d and reversal %d", saleID, reversalID)
	}
}

func TestLedgerPostPaymentReference(t *testing.T) {
	pool := storetest.MigratedDB(t)
	ctx := t.Context()
	journal := ledger.New(pool)
	const (
		agentID   = "0193a0b0-0000-7000-8000-000000000003"
		paymentID = "0193a0b0-0000-7000-8000-000000000004"
	)
	if _, err := pool.Exec(ctx, "INSERT INTO agents (id, name) VALUES ($1, 'Ledger test')", agentID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO payments (id, agent_id, service_id, idempotency_key, state, request, amount, network, asset, pay_to, payer)
SELECT $1, $2, id, 'ledger-reserve', 'RESERVED', '{}', $3, network, asset, pay_to,
       '0x0000000000000000000000000000000000000001'
FROM services WHERE gateway_path = '/paid/market-data'`, paymentID, agentID, int64(money.Unit)); err != nil {
		t.Fatal(err)
	}
	entry, err := ledger.ReserveEntry(paymentID, agentID, money.Unit)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := store.New(pool).WithTx(ctx, func(tx pgx.Tx) error {
		var err error
		id, err = journal.Post(ctx, tx, entry)
		return err
	}); err != nil {
		t.Fatalf("post payment entry: %v", err)
	}

	var payment string
	var sale *string
	const query = "SELECT payment_id::text, sale_id::text FROM journal_entries WHERE id = $1"
	if err := pool.QueryRow(ctx, query, id).Scan(&payment, &sale); err != nil {
		t.Fatal(err)
	}
	if payment != paymentID || sale != nil {
		t.Fatalf("payment = %q, sale = %v, want payment %s with no sale", payment, sale, paymentID)
	}
}

func TestLedgerPostRejectsInvalidEntriesAndRespectsRollback(t *testing.T) {
	pool := storetest.MigratedDB(t)
	ctx := t.Context()
	db := store.New(pool)
	journal := ledger.New(pool)
	sale, err := ledger.RevenueEntry(testSaleID, testMerchantID, money.Unit)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.WithTx(ctx, func(tx pgx.Tx) error {
		empty := ledger.Entry{Kind: ledger.KindSale}
		if _, err := journal.Post(ctx, tx, empty); !errors.Is(err, ledger.ErrUnbalanced) {
			t.Fatalf("empty entry: got %v, want %v", err, ledger.ErrUnbalanced)
		}

		unbalanced := sale
		unbalanced.Postings = []ledger.Posting{
			{Account: inboundAccount, Amount: -money.Unit},
			{Account: revenueAccount, Amount: 2 * money.Unit},
		}
		if _, err := journal.Post(ctx, tx, unbalanced); !errors.Is(err, ledger.ErrUnbalanced) {
			t.Fatalf("nonzero total: got %v, want %v", err, ledger.ErrUnbalanced)
		}

		unknown := ledger.Entry{
			Kind: ledger.KindSale,
			Postings: []ledger.Posting{
				{Account: inboundAccount, Amount: -money.Unit},
				{Account: "missing:account", Amount: money.Unit},
			},
		}
		if _, err := journal.Post(ctx, tx, unknown); !errors.Is(err, ledger.ErrAccountNotFound) {
			t.Fatalf("unknown account: got %v, want %v", err, ledger.ErrAccountNotFound)
		}

		var entries, postings int
		var sequenceUsed bool
		if err := tx.QueryRow(ctx, `
SELECT (SELECT count(*) FROM journal_entries), (SELECT count(*) FROM postings),
       (SELECT is_called FROM journal_entries_id_seq)`).Scan(&entries, &postings, &sequenceUsed); err != nil {
			return err
		}
		if entries != 0 || postings != 0 || sequenceUsed {
			t.Fatalf("rejected entries touched the journal: entries=%d postings=%d sequence used=%t", entries, postings, sequenceUsed)
		}
		return nil
	}); err != nil {
		t.Fatalf("commit after rejected entries: %v", err)
	}

	rollback := errors.New("roll back the surrounding operation")
	err = db.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := journal.Post(ctx, tx, sale); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("rollback: got %v, want %v", err, rollback)
	}
	requireBalance(t, journal, revenueAccount, 0)
	var entries, postings int
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM journal_entries), (SELECT count(*) FROM postings)`).Scan(&entries, &postings); err != nil {
		t.Fatal(err)
	}
	if entries != 0 || postings != 0 {
		t.Fatalf("after rollback: entries=%d postings=%d, want zero", entries, postings)
	}
}

func TestLedgerBalanceOverflow(t *testing.T) {
	pool := storetest.MigratedDB(t)
	ctx := t.Context()
	db := store.New(pool)
	journal := ledger.New(pool)

	for _, amount := range []money.Amount{money.Max, money.Unit, money.Unit} {
		sale, err := ledger.RevenueEntry(testSaleID, testMerchantID, amount)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.WithTx(ctx, func(tx pgx.Tx) error {
			_, err := journal.Post(ctx, tx, sale)
			return err
		}); err != nil {
			t.Fatalf("post sale of %d: %v", amount, err)
		}
		if amount == money.Max {
			requireBalance(t, journal, revenueAccount, money.Max)
			requireBalance(t, journal, inboundAccount, -money.Max)
		}
	}
	for _, account := range []string{revenueAccount, inboundAccount} {
		if _, err := journal.Balance(ctx, account); !errors.Is(err, money.ErrOverflow) {
			t.Errorf("balance of %s: got %v, want %v", account, err, money.ErrOverflow)
		}
	}
}

func requireBalance(t *testing.T, journal *ledger.Ledger, account string, want money.Amount) {
	t.Helper()
	got, err := journal.Balance(t.Context(), account)
	if err != nil || got != want {
		t.Fatalf("balance of %s = %d, err = %v, want %d", account, got, err, want)
	}
}
