//go:build integration

package events_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/cache"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

func TestConsumersSurviveRestart(t *testing.T) {
	ctx := t.Context()
	js, pool := eventWorkerServices(t)
	clk := clock.System{}
	const unknown = "agentpay.events.payment.unknown"
	const payload = `{"payment_id":"0193a0b0-0000-7000-8000-000000000610","state":"UNKNOWN"}`
	const beforeID = "0193a0b0-0000-7000-8000-000000000611"
	const unknownID = "0193a0b0-0000-7000-8000-000000000612"
	const settledID = "0193a0b0-0000-7000-8000-000000000613"
	publish := func(subject, id, data string) {
		t.Helper()
		if _, err := js.Publish(ctx, subject, []byte(data), jetstream.WithMsgID(id)); err != nil {
			t.Fatal(err)
		}
	}

	stop := startEventWorker(t, pool, clk, nil, func() {}, "first")
	publish(unknown, beforeID, payload)
	reconcileBefore := waitConsumerAcks(t, js, events.ReconcileConsumer, 1, 5*time.Second)
	statsBefore := waitConsumerAcks(t, js, events.StatsConsumer, 1, 5*time.Second)
	stop()

	publish(unknown, unknownID, payload)
	publish(auditSubject, settledID, auditPayload)
	restartedCache := cache.NewMemory(clk)
	startEventWorker(t, pool, clk, restartedCache, func() {}, "restarted")
	// A pull already waiting at broker shutdown can own a delivery until its 30 s AckWait.
	reconcileAfter := waitConsumerAcks(t, js, events.ReconcileConsumer, 2, 45*time.Second)
	statsAfter := waitConsumerAcks(t, js, events.StatsConsumer, 3, 45*time.Second)
	if !reconcileBefore.Created.Equal(reconcileAfter.Created) || !statsBefore.Created.Equal(statsAfter.Created) {
		t.Fatal("restart recreated a durable consumer")
	}

	for name, want := range map[string][]string{
		events.ReconcileConsumer: {beforeID, unknownID},
		events.StatsConsumer:     {beforeID, unknownID, settledID},
	} {
		var got []string
		if err := pool.QueryRow(ctx, `
SELECT array_agg(event_id::text ORDER BY event_id) FROM processed_events WHERE consumer = $1`, name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s processed %v, want %v", name, got, want)
		}
	}
	waitForEventWorker(t, 5*time.Second, "stats cache refresh after restart", func(ctx context.Context) bool {
		snapshot, found, err := restartedCache.Get(ctx, "stats:payment-events:v1")
		if err != nil {
			t.Fatal(err)
		}
		return found && json.Valid(snapshot)
	})
}

func TestUnknownEventTriggersReconcile(t *testing.T) {
	_, pool := eventWorkerServices(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0).UTC())
	budgets := budget.New(ledger.New(pool), clk)
	future := clk.Now().Add(time.Hour)
	triggered := insertWorkerUnknown(t, pool, budgets, clk.Now(), future, 1)
	repo := &observedReconcileRepo{
		PostgresRepository: reconcile.NewPostgresRepository(pool, budgets),
		firstPoll:          make(chan struct{}),
	}
	chain := workerSettlementChain{timestamp: clk.Now()}
	service := reconcile.NewService(repo, chain, clk, nil)
	startEventTask(t, service.Run)

	select {
	case <-repo.firstPoll:
	case <-time.After(5 * time.Second):
		t.Fatal("reconciler did not complete its initial query")
	}
	stop := startEventWorker(t, pool, clk, nil, service.Notify, "trigger")
	// Only the consumer can make this payment due while the test clock is fixed.
	// The deadline requires a wake before the ten-second poll.
	waitForWorkerSettlement(t, pool, triggered, common.Hash{1}, 5*time.Second)
	stop()

	fallback := insertWorkerUnknown(t, pool, budgets, clk.Now(), clk.Now(), 2)
	waitForWorkerSettlement(t, pool, fallback, common.Hash{2}, 15*time.Second)
	var unpublished bool
	if err := pool.QueryRow(t.Context(), `
SELECT EXISTS (SELECT 1 FROM outbox_events WHERE payment_id = $1
               AND type = 'payment.unknown' AND published_at IS NULL)`, fallback).Scan(&unpublished); err != nil {
		t.Fatal(err)
	}
	if !unpublished {
		t.Fatal("polling fallback payment's UNKNOWN event should still be unpublished")
	}
}

func eventWorkerServices(t *testing.T) (jetstream.JetStream, *pgxpool.Pool) {
	t.Helper()
	_, js := consumerJetStream(t)
	pool := storetest.MigratedDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ensureConsumerTestStream(t, ctx, js, events.StreamName, events.EnsureStream)
	ensureConsumerTestStream(t, ctx, js, events.FailureStreamName, func(ctx context.Context, mgr jetstream.StreamManager) error {
		_, err := events.EnsureFailureConsumer(ctx, mgr)
		return err
	})
	return js, pool
}

func startEventWorker(t *testing.T, pool *pgxpool.Pool, clk clock.Clock, stats cache.Cache, wake func(), id string) func() {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	worker, err := app.NewEventWorker(pool, os.Getenv("NATS_URL"), clk, log, prometheus.NewRegistry(), stats, wake, id)
	if err != nil {
		t.Fatal(err)
	}
	return startEventTask(t, worker.Run)
}

func startEventTask(t *testing.T, run func(context.Context) error) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("worker stopped with error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	})
	t.Cleanup(stop)
	return stop
}

func waitConsumerAcks(t *testing.T, js jetstream.JetStream, name string, count uint64, timeout time.Duration) *jetstream.ConsumerInfo {
	t.Helper()
	var info *jetstream.ConsumerInfo
	waitForEventWorker(t, timeout, name+" acknowledgments", func(ctx context.Context) bool {
		consumer, err := js.Consumer(ctx, events.StreamName, name)
		if err != nil {
			return false
		}
		info = consumer.CachedInfo()
		return info.AckFloor.Consumer >= count && info.NumAckPending == 0 && info.NumPending == 0
	})
	if cfg := info.Config; cfg.Durable != name || cfg.AckPolicy != jetstream.AckExplicitPolicy || cfg.MaxDeliver != 8 {
		t.Fatalf("%s configuration: %+v", name, cfg)
	}
	return info
}

func waitForEventWorker(t *testing.T, timeout time.Duration, description string, ready func(context.Context) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !ready(ctx) {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", description)
		case <-ticker.C:
		}
	}
}

type observedReconcileRepo struct {
	*reconcile.PostgresRepository
	firstPoll chan struct{}
	once      sync.Once
}

func (r *observedReconcileRepo) LoadDue(ctx context.Context, now time.Time, limit int) ([]reconcile.UnknownPayment, error) {
	rows, err := r.PostgresRepository.LoadDue(ctx, now, limit)
	if err == nil {
		r.once.Do(func() { close(r.firstPoll) })
	}
	return rows, err
}

type workerSettlementChain struct{ timestamp time.Time }

func (c workerSettlementChain) ConfirmedBlock(context.Context) (reconcile.Block, error) {
	return reconcile.Block{Number: 1, Timestamp: c.timestamp}, nil
}

func (workerSettlementChain) AuthorizationState(context.Context, common.Address, [32]byte, *uint64) (bool, error) {
	return true, nil
}

func (workerSettlementChain) FindSettlementTx(_ context.Context, _ common.Address, nonce [32]byte, _ string, _ *uint64, _ uint64) (common.Hash, error) {
	return common.Hash{nonce[0]}, nil
}

func insertWorkerUnknown(t *testing.T, pool *pgxpool.Pool, budgets *budget.Repository, now, next time.Time, nonce byte) string {
	t.Helper()
	ctx := t.Context()
	in := store.NewPurchasePayment{IdempotencyKey: fmt.Sprintf("worker-unknown-%d", nonce), Request: json.RawMessage(`{"method":"GET"}`)}
	if err := pool.QueryRow(ctx, "INSERT INTO agents (name) VALUES ($1) RETURNING id", in.IdempotencyKey).Scan(&in.AgentID); err != nil {
		t.Fatal(err)
	}
	const service = "SELECT id, price, network, asset, pay_to FROM services WHERE gateway_path = '/paid/market-data'"
	if err := pool.QueryRow(ctx, service).Scan(&in.ServiceID, &in.Amount, &in.Network, &in.Asset, &in.PayTo); err != nil {
		t.Fatal(err)
	}
	auth := store.PurchaseAuthorization{
		Payer: common.Address{1}.Hex(), Nonce: [32]byte{nonce},
		ValidAfter: now.Add(-time.Minute), ValidBefore: now.Add(time.Minute),
	}

	var id string
	if err := store.New(pool).WithTx(ctx, func(tx pgx.Tx) error {
		row, err := store.CreatePurchasePayment(ctx, tx, in)
		if err != nil {
			return err
		}
		id = row.ID
		if err := budgets.Fund(ctx, tx, in.AgentID, in.Amount); err != nil {
			return err
		}
		if err := store.ApproveAndReserve(ctx, tx, budgets, id, row.Version); err != nil {
			return err
		}
		reserved, err := store.GetPurchasePayment(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := store.PreparePurchasePayment(ctx, tx, id, reserved.Version, auth); err != nil {
			return err
		}
		if err := store.MarkPurchasePaymentSigned(ctx, tx, id, reserved.Version+1, store.SignedPurchasePayment{
			PurchaseAuthorization: auth, Payload: "c2lnbmVk",
		}); err != nil {
			return err
		}
		if _, err := store.Transition(ctx, tx, id, payment.StateSigned, reserved.Version+2, payment.EventSubmit); err != nil {
			return err
		}
		if err := store.MarkPurchasePaymentUnknown(ctx, tx, id, reserved.Version+3, store.PurchasePaymentUnknown{
			Reason: "lost response",
		}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE payments SET recon_next_check_at = $2 WHERE id = $1", id, next)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func waitForWorkerSettlement(t *testing.T, pool *pgxpool.Pool, id string, hash common.Hash, timeout time.Duration) {
	t.Helper()
	waitForEventWorker(t, timeout, "settled payment "+id, func(ctx context.Context) bool {
		var state string
		var txHash *string
		var attempts int
		if err := pool.QueryRow(ctx, "SELECT state, tx_hash, recon_attempts FROM payments WHERE id = $1", id).
			Scan(&state, &txHash, &attempts); err != nil {
			t.Fatal(err)
		}
		if state == string(payment.StateUnknown) {
			return false
		}
		if state != string(payment.StateSettled) || txHash == nil || *txHash != hash.Hex() || attempts != 1 {
			t.Fatalf("payment %s: state=%s tx=%v reconciliation attempts=%d", id, state, txHash, attempts)
		}
		return true
	})
}
