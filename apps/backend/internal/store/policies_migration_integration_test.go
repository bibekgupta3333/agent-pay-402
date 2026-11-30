//go:build integration

package store

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

const (
	lastM2Migration      = "0012_payment_runtime.sql"
	policyMigration      = "0013_policy.sql"
	policyFenceMigration = "0014_policy_reservation_fence.sql"
)

func migrationsThrough(t *testing.T, last string) fstest.MapFS {
	t.Helper()
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	previous := fstest.MapFS{}
	for _, name := range names {
		if name > last {
			continue
		}
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		previous[name] = &fstest.MapFile{Data: body}
	}
	return previous
}

func TestPolicyMigrationBackfillsAndFollowsAgentCreation(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	if n, err := NewMigrator(pool, migrationsThrough(t, lastM2Migration), nil).Migrate(ctx); err != nil || n != 12 {
		t.Fatalf("migrate through 0012: applied %d, err %v", n, err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO agents (name, status) VALUES ('old-active', 'active'), ('old-paused', 'paused')"); err != nil {
		t.Fatal(err)
	}
	if n, err := NewMigrator(pool, migrationsThrough(t, policyMigration), nil).Migrate(ctx); err != nil || n != 1 {
		t.Fatalf("migrate 0013: applied %d, err %v", n, err)
	}
	if got := count(t, pool, "SELECT count(*) FROM policies WHERE rules = '{}'::jsonb AND version = 1"); got != 2 {
		t.Fatalf("backfilled %d default policies, want 2", got)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var agentID string
	if err := tx.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('new-agent') RETURNING id::text").Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	var validDefault bool
	if err := tx.QueryRow(ctx, `SELECT rules = '{}'::jsonb AND version = 1 AND updated_at IS NOT NULL
		FROM policies WHERE agent_id = $1`, agentID).Scan(&validDefault); err != nil || !validDefault {
		t.Fatalf("new agent default policy in creation transaction = %t, err %v", validDefault, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := count(t, pool, "SELECT count(*) FROM policies"); got != 2 {
		t.Fatalf("policies after agent creation rolled back = %d, want 2", got)
	}
}

func TestPolicyMigrationFencesLegacyReservationsAndDrainsExistingHolds(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	if _, err := NewMigrator(pool, migrationsThrough(t, lastM2Migration), nil).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db := New(pool)
	journal := ledger.New(pool)
	budgets := budget.New(journal, clock.System{})

	var in NewPurchasePayment
	in.Request = []byte(`{"method":"GET"}`)
	in.Payer = "0x0000000000000000000000000000000000000001"
	if err := pool.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('Cutover fixture') RETURNING id").Scan(&in.AgentID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT id, price, network, asset, pay_to FROM services
		WHERE gateway_path = '/paid/market-data'`).Scan(&in.ServiceID, &in.Amount, &in.Network, &in.Asset, &in.PayTo); err != nil {
		t.Fatal(err)
	}
	runTx := func(fn func(pgx.Tx) error) {
		t.Helper()
		if err := db.WithTx(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	create := func(key string) PurchasePayment {
		t.Helper()
		input := in
		input.IdempotencyKey = key
		var row PurchasePayment
		runTx(func(tx pgx.Tx) error {
			var err error
			row, err = CreatePurchasePayment(ctx, tx, input)
			return err
		})
		return row
	}

	// This is the M2 reservation path, using the same SQL transitions without a marker.
	legacyReserve := func(tx pgx.Tx, row PurchasePayment) error {
		if _, err := transition(ctx, tx, row.ID, payment.StateCreated, row.Version, payment.EventPolicyAllow); err != nil {
			return err
		}
		if err := budgets.Reserve(ctx, tx, row.ID, row.AgentID, row.Amount); err != nil {
			return err
		}
		_, err := transition(ctx, tx, row.ID, payment.StateApproved, row.Version+1, payment.EventReserve)
		return err
	}
	heldForSettlement := create("already-held-to-settle")
	heldForRelease := create("already-held-to-release")
	unapproved := create("created-before-policy")
	runTx(func(tx pgx.Tx) error {
		if err := budgets.Fund(ctx, tx, in.AgentID, 4*in.Amount); err != nil {
			return err
		}
		if err := legacyReserve(tx, heldForSettlement); err != nil {
			return err
		}
		return legacyReserve(tx, heldForRelease)
	})

	if n, err := NewMigrator(pool, migrationsThrough(t, policyMigration), nil).Migrate(ctx); err != nil || n != 1 {
		t.Fatalf("migrate 0013: applied %d, err %v", n, err)
	}
	if n, err := NewMigrator(pool, migrationsThrough(t, policyFenceMigration), nil).Migrate(ctx); err != nil || n != 1 {
		t.Fatalf("migrate 0014: applied %d, err %v", n, err)
	}

	// An old binary can still create a row on application rollback. Neither that
	// row nor a row queued before the upgrade can acquire a new hold.
	createdAfterCutover := create("created-after-policy")
	for _, row := range []PurchasePayment{unapproved, createdAfterCutover} {
		err := db.WithTx(ctx, func(tx pgx.Tx) error { return legacyReserve(tx, row) })
		requirePolicyFence(t, err)
	}
	_, err := pool.Exec(ctx, "UPDATE payments SET state = 'RESERVED' WHERE id = $1", unapproved.ID)
	requirePolicyFence(t, err)
	err = db.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, setPolicyApproval, createdAfterCutover.ID); err != nil {
			return err
		}
		return legacyReserve(tx, unapproved)
	})
	requirePolicyFence(t, err)
	for _, row := range []PurchasePayment{unapproved, createdAfterCutover} {
		got, err := GetPurchasePayment(ctx, pool, row.ID)
		if err != nil || got.State != payment.StateCreated || got.Version != row.Version {
			t.Fatalf("fenced payment = %s at version %d, err %v", got.State, got.Version, err)
		}
		events, err := ListPurchasePaymentEvents(ctx, pool, row.ID)
		if err != nil || len(events) != 1 || events[0].ToState != payment.StateCreated {
			t.Fatalf("fenced payment events = %+v, err %v", events, err)
		}
	}

	// These are the original hold completion paths an M2 binary can still use.
	runTx(func(tx pgx.Tx) error {
		id := heldForSettlement.ID
		now := time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)
		auth := PurchaseAuthorization{
			Payer: in.Payer, Nonce: [32]byte{1}, ValidAfter: now, ValidBefore: now.Add(time.Minute),
		}
		if err := PreparePurchasePayment(ctx, tx, id, 3, auth); err != nil {
			return err
		}
		if err := MarkPurchasePaymentSigned(ctx, tx, id, 4, SignedPurchasePayment{
			PurchaseAuthorization: auth, Payload: "c2lnbmVk",
		}); err != nil {
			return err
		}
		if _, err := Transition(ctx, tx, id, payment.StateSigned, 5, payment.EventSubmit); err != nil {
			return err
		}
		if err := CompletePurchasePayment(ctx, tx, budgets, id, payment.StateSubmitted, 6, PurchasePaymentCompletion{
			Event:  payment.EventSettleOK,
			TxHash: "0xabababababababababababababababababababababababababababababababab",
		}); err != nil {
			return err
		}
		return CompletePurchasePayment(ctx, tx, budgets, heldForRelease.ID, payment.StateReserved, 3, PurchasePaymentCompletion{
			Event: payment.EventAbandon, Reason: "window expired",
		})
	})

	// The current reservation path supplies its own marker and clears it before
	// another reservation can run in the same parent transaction.
	runTx(func(tx pgx.Tx) error {
		if err := ApproveAndReserve(ctx, tx, budgets, unapproved.ID, unapproved.Version); err != nil {
			return err
		}
		var marker string
		if err := tx.QueryRow(ctx, "SELECT current_setting('agentpay.policy_approval_payment')").Scan(&marker); err != nil {
			return err
		}
		if marker != "" {
			t.Fatalf("reservation marker survived helper: %q", marker)
		}
		return nil
	})

	for id, want := range map[string]payment.State{
		heldForSettlement.ID: payment.StateSettled,
		heldForRelease.ID:    payment.StateFailed,
		unapproved.ID:        payment.StateReserved,
	} {
		got, err := GetPurchasePayment(ctx, pool, id)
		if err != nil || got.State != want {
			t.Fatalf("payment %s = %s, want %s, err %v", id, got.State, want, err)
		}
	}
	var reserved, spent money.Amount
	if err := pool.QueryRow(ctx, "SELECT reserved, spent FROM budgets WHERE agent_id = $1", in.AgentID).
		Scan(&reserved, &spent); err != nil || reserved != in.Amount || spent != in.Amount {
		t.Fatalf("reserved=%s spent=%s, want %s for each, err %v", reserved, spent, in.Amount, err)
	}
	for _, kind := range []string{"reserved", "spent"} {
		got, err := journal.Balance(ctx, "agent:"+in.AgentID+":"+kind)
		if err != nil || got != in.Amount {
			t.Fatalf("%s ledger balance = %s, want %s, err %v", kind, got, in.Amount, err)
		}
	}
}

func requirePolicyFence(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55000" || pgErr.ConstraintName != "payments_require_policy_aware_reservation" {
		t.Fatalf("reservation error = %v, want policy-aware writer fence", err)
	}
}
