//go:build integration

package reconcile_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/purchase"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
)

func (f postgresFixture) claimPurchase(t *testing.T, row store.PurchasePayment, attach bool) (*idempotency.Repository, purchase.Request, [32]byte) {
	t.Helper()
	ctx := t.Context()
	req := purchase.Request{ServiceID: row.ServiceID, Request: row.Request}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(append([]byte("POST/v1/purchases"), body...))
	keys := idempotency.New(f.db, f.clock)
	claim, err := keys.Begin(ctx, row.AgentID, row.IdempotencyKey, hash)
	if err != nil || claim.LeaseToken == "" {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	if attach {
		if err := f.db.WithTx(ctx, func(tx pgx.Tx) error {
			return keys.AttachPayment(ctx, tx, row.AgentID, row.IdempotencyKey, claim.LeaseToken, row.ID)
		}); err != nil {
			t.Fatal(err)
		}
	}
	return keys, req, hash
}

type reconcileAfterClaim struct {
	*idempotency.Repository
	apply func() error
}

func (r reconcileAfterClaim) Begin(ctx context.Context, agentID, key string, hash [32]byte) (idempotency.Claim, error) {
	claim, err := r.Repository.Begin(ctx, agentID, key, hash)
	if errors.Is(err, idempotency.ErrInProgress) {
		if applyErr := r.apply(); applyErr != nil {
			return idempotency.Claim{}, applyErr
		}
	}
	return claim, err
}

func TestPostgresReconcileReplaysTerminalPurchaseBeforeLeaseExpiry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  payment.Event
		tx     common.Hash
		state  purchase.State
		status int
		err    error
	}{
		{name: "settled", event: payment.EventChainUsed, tx: common.Hash{0x34}, state: purchase.StateSettled, status: http.StatusOK},
		{name: "expired", event: payment.EventChainExpiredUnused, state: purchase.StateFailed, status: http.StatusBadGateway, err: purchase.ErrPaymentFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPostgresFixture(t)
			ctx := t.Context()
			const key = "same-key"
			row := f.unknown(t, "purchase/"+key, 1, common.Hash{}, true)
			keys, req, hash := f.claimPurchase(t, row, true)
			writer := purchase.NewFinancialPostgres(f.pool, f.budgets, keys)
			service := purchase.NewFinancialService(writer, keys, purchase.NewPostgresRepository(f.pool), nil, nil, f.clock, nil)

			before, _, replayed, err := service.Create(ctx, row.AgentID, key, req)
			if err != nil || !replayed || before.State != purchase.StateUnknown {
				t.Fatalf("before reconciliation = %+v, replayed %t, %v", before, replayed, err)
			}
			if claim, err := keys.Begin(ctx, row.AgentID, row.IdempotencyKey, hash); !errors.Is(err, idempotency.ErrInProgress) || claim.RetryAfter < 30*time.Second {
				t.Fatalf("original lease should still be active: %+v, %v", claim, err)
			}

			result := reconcile.Result{
				CheckedAt: f.clock.Now(), Event: tc.event, AuthState: new(tc.event == payment.EventChainUsed), TxHash: tc.tx,
			}
			// Resolve the payment after Begin reports a live lease but before
			// the API loads the attached payment.
			racingKeys := reconcileAfterClaim{keys, func() error {
				return f.repo.Apply(ctx, row.ID, int64(row.Version), result)
			}}
			racingService := purchase.NewFinancialService(writer, racingKeys, purchase.NewPostgresRepository(f.pool), nil, nil, f.clock, nil)
			raced, _, replayed, err := racingService.Create(ctx, row.AgentID, key, req)
			if !errors.Is(err, tc.err) || !replayed || raced.State != tc.state || raced.ID != row.ID {
				t.Fatalf("same-key reply across reconciliation commit = %+v, replayed %t, %v", raced, replayed, err)
			}
			after, _, replayed, err := service.Create(ctx, row.AgentID, key, req)
			if !errors.Is(err, tc.err) || !replayed || after.State != tc.state || after.ID != row.ID {
				t.Fatalf("same-key reply = %+v, replayed %t, %v", after, replayed, err)
			}
			claim, err := keys.Begin(ctx, row.AgentID, row.IdempotencyKey, hash)
			if err != nil || claim.Replay == nil || claim.Replay.StatusCode != tc.status || claim.PaymentID != row.ID || claim.LeaseToken != "" {
				t.Fatalf("durable reply = %+v, %v", claim, err)
			}
			var envelope purchase.Envelope
			if err := json.Unmarshal(claim.Replay.Body, &envelope); err != nil || envelope.Payment.ID != row.ID || envelope.Payment.State != tc.state {
				t.Fatalf("durable envelope = %+v, %v", envelope, err)
			}
			if tc.state == purchase.StateSettled &&
				(envelope.Payment.SettledAt == nil || envelope.Payment.TxHash == nil || *envelope.Payment.TxHash != tc.tx.Hex()) {
				t.Fatalf("settlement evidence missing from reply: %+v", envelope.Payment)
			}
			req.Request = json.RawMessage(`{"method":"POST"}`)
			if _, _, _, err := service.Create(ctx, row.AgentID, key, req); !errors.Is(err, purchase.ErrIdempotencyConflict) {
				t.Fatalf("same key with a changed request = %v", err)
			}
			f.requireCleanAudit(t)
		})
	}
}

func TestPostgresReconcileRollsBackIfReplayCannotBeWritten(t *testing.T) {
	f := newPostgresFixture(t)
	ctx := t.Context()
	row := f.unknown(t, "purchase/rollback-reply", 1, common.Hash{}, true)
	keys, _, hash := f.claimPurchase(t, row, true)
	const reject = `ALTER TABLE idempotency_keys ADD CONSTRAINT fixture_no_reply CHECK (status <> 'completed')`
	if _, err := f.pool.Exec(ctx, reject); err != nil {
		t.Fatal(err)
	}
	result := reconcile.Result{
		CheckedAt: f.clock.Now(), Event: payment.EventChainUsed, AuthState: new(true), TxHash: common.Hash{0x35},
	}
	var pgErr *pgconn.PgError
	if err := f.repo.Apply(ctx, row.ID, int64(row.Version), result); !errors.As(err, &pgErr) || pgErr.ConstraintName != "fixture_no_reply" {
		t.Fatalf("wanted planted reply failure, got %v", err)
	}
	f.requirePayment(t, row, payment.StateUnknown, 0, 0, "")
	if claim, err := keys.Begin(ctx, row.AgentID, row.IdempotencyKey, hash); !errors.Is(err, idempotency.ErrInProgress) || claim.PaymentID != row.ID {
		t.Fatalf("claim after rollback = %+v, %v", claim, err)
	}
	f.requireCleanAudit(t)
}

func TestPostgresReconcileLeavesUnattachedClaimAlone(t *testing.T) {
	f := newPostgresFixture(t)
	row := f.unknown(t, "purchase/unattached", 1, common.Hash{}, true)
	keys, _, hash := f.claimPurchase(t, row, false)
	result := reconcile.Result{
		CheckedAt: f.clock.Now(), Event: payment.EventChainExpiredUnused, AuthState: new(false),
	}
	if err := f.repo.Apply(t.Context(), row.ID, int64(row.Version), result); err != nil {
		t.Fatal(err)
	}
	f.requirePayment(t, row, payment.StateFailed, 1, 1, payment.EventChainExpiredUnused)
	if claim, err := keys.Begin(t.Context(), row.AgentID, row.IdempotencyKey, hash); !errors.Is(err, idempotency.ErrInProgress) || claim.PaymentID != "" {
		t.Fatalf("unattached claim was changed: %+v, %v", claim, err)
	}
}
