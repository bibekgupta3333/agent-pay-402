package reconcile_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/reconcile"
)

type applied struct {
	id      string
	version int64
	result  reconcile.Result
}

type fakeRepo struct {
	rows     []reconcile.UnknownPayment
	loadErr  error
	applyErr error
	onLoad   func()
	loadedAt time.Time
	limit    int
	applied  []applied
}

func (r *fakeRepo) LoadDue(_ context.Context, now time.Time, limit int) ([]reconcile.UnknownPayment, error) {
	r.loadedAt, r.limit = now, limit
	if r.onLoad != nil {
		r.onLoad()
	}
	return r.rows, r.loadErr
}

func (r *fakeRepo) Apply(_ context.Context, id string, version int64, result reconcile.Result) error {
	r.applied = append(r.applied, applied{id, version, result})
	return r.applyErr
}

type fakeChain struct {
	t         *testing.T
	block     reconcile.Block
	blockErr  error
	authErr   error
	badPayer  common.Address
	used      bool
	hash      common.Hash
	lookupErr error
	wantRow   reconcile.UnknownPayment
	headReads int
	authReads int
	logReads  int
}

func (f *fakeChain) ConfirmedBlock(context.Context) (reconcile.Block, error) {
	f.headReads++
	return f.block, f.blockErr
}

func (f *fakeChain) AuthorizationState(_ context.Context, payer common.Address, nonce [32]byte, block *uint64) (bool, error) {
	f.t.Helper()
	f.authReads++
	if block == nil || *block != f.block.Number {
		f.t.Fatalf("authorization read block = %v, want %d", block, f.block.Number)
	}
	if payer == f.badPayer && f.authErr != nil {
		return false, f.authErr
	}
	if payer != f.wantRow.Payer || nonce != f.wantRow.Nonce {
		f.t.Fatalf("authorization = %s, %x", payer, nonce)
	}
	return f.used, nil
}

func (f *fakeChain) FindSettlementTx(_ context.Context, payer common.Address, nonce [32]byte, stored string, hint *uint64, to uint64) (common.Hash, error) {
	f.t.Helper()
	f.logReads++
	row := f.wantRow
	if payer != row.Payer || nonce != row.Nonce || stored != row.StoredTxHash || hint != row.LogFromBlock || to != f.block.Number {
		f.t.Fatal("settlement lookup did not use the loaded authorization and confirmed block")
	}
	return f.hash, f.lookupErr
}

func TestReconcileBranches(t *testing.T) {
	expiry := time.Unix(2000, 0).UTC()
	hint := uint64(40)
	tx := common.Hash{1}
	readErr := errors.New("RPC unavailable")
	for _, tc := range []struct {
		name         string
		blockOffset  time.Duration
		clockOffset  time.Duration
		used         bool
		tx           common.Hash
		authErr      error
		logErr       error
		want         payment.Event
		wantLogReads int
	}{
		{name: "confirmed transfer settles", used: true, tx: tx, blockOffset: time.Second, want: payment.EventChainUsed, wantLogReads: 1},
		{name: "true state without evidence stays unknown after expiry", used: true, blockOffset: time.Second, wantLogReads: 1},
		{name: "unused at exact expiry fails", clockOffset: -time.Hour, want: payment.EventChainExpiredUnused},
		{name: "unused after expiry fails", blockOffset: time.Second, want: payment.EventChainExpiredUnused},
		{name: "local clock past expiry cannot release", blockOffset: -time.Second, clockOffset: time.Hour},
		{name: "nonce RPC error stays unknown", authErr: readErr},
		{name: "evidence RPC error stays unknown", used: true, tx: tx, logErr: readErr, wantLogReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := expiry.Add(tc.clockOffset)
			row := reconcile.UnknownPayment{
				ID: "payment-1", Version: 7, Payer: payer, Nonce: nonce,
				ValidBefore: expiry, StoredTxHash: tx.Hex(), LogFromBlock: &hint,
			}
			repo := &fakeRepo{rows: []reconcile.UnknownPayment{row}}
			chain := &fakeChain{
				t: t, block: reconcile.Block{Number: 42, Timestamp: expiry.Add(tc.blockOffset)},
				wantRow: row, badPayer: row.Payer, authErr: tc.authErr,
				used: tc.used, hash: tc.tx, lookupErr: tc.logErr,
			}
			err := reconcile.NewService(repo, chain, clock.NewFake(now), nil).PollOnce(t.Context())
			wantErr := errors.Join(tc.authErr, tc.logErr)
			if (err != nil) != (wantErr != nil) || wantErr != nil && !errors.Is(err, readErr) {
				t.Fatalf("PollOnce = %v, want %v", err, wantErr)
			}
			if !repo.loadedAt.Equal(now) || repo.limit != 100 || len(repo.applied) != 1 ||
				chain.headReads != 1 || chain.authReads != 1 || chain.logReads != tc.wantLogReads {
				t.Fatalf("unexpected repository or chain calls: repo=%+v chain=%+v", repo, chain)
			}
			a := repo.applied[0]
			got := a.result
			wantTx, next := common.Hash{}, time.Time{}
			if tc.want == payment.EventChainUsed {
				wantTx = tx
			}
			if tc.want == "" {
				next = now.Add(10 * time.Second)
			}
			if a.id != row.ID || a.version != row.Version || got.Event != tc.want || got.TxHash != wantTx ||
				!got.CheckedAt.Equal(now) || !got.NextCheckAt.Equal(next) || (got.ReadError != nil) != (wantErr != nil) {
				t.Fatalf("applied = %+v, want event %q, tx %s, next %s", a, tc.want, wantTx, next)
			}
			if (got.AuthState == nil) != (tc.authErr != nil) || got.AuthState != nil && *got.AuthState != tc.used {
				t.Fatalf("incorrect recorded authorization state: %+v", got)
			}
		})
	}
}

func TestReconcileContinuesAfterRowErrors(t *testing.T) {
	now := time.Unix(2000, 0)
	good := reconcile.UnknownPayment{ID: "good", Version: 7, Payer: payer, ValidBefore: now}
	bad := reconcile.UnknownPayment{ID: "bad", Version: 6, Payer: common.Address{1}, ValidBefore: now}
	readErr := errors.New("RPC unavailable")
	writeErr := errors.New("write failed")
	repo := &fakeRepo{rows: []reconcile.UnknownPayment{bad, good}, applyErr: writeErr}
	chain := &fakeChain{
		t: t, block: reconcile.Block{Number: 42, Timestamp: now},
		wantRow: good, badPayer: bad.Payer, authErr: readErr,
	}
	err := reconcile.NewService(repo, chain, clock.NewFake(now), nil).PollOnce(t.Context())
	if !errors.Is(err, readErr) || !errors.Is(err, writeErr) {
		t.Fatalf("PollOnce did not report both errors: %v", err)
	}
	if chain.headReads != 1 || len(repo.applied) != 2 || repo.applied[0].result.Event != "" ||
		repo.applied[1].result.Event != payment.EventChainExpiredUnused {
		t.Fatalf("batch did not continue: %+v", repo.applied)
	}
}

func TestReconcileCanceledAuthorizationRPC(t *testing.T) {
	log, hash := logFixture(t)
	canceledTopic := crypto.Keccak256Hash([]byte("AuthorizationCanceled(address,bytes32)"))
	log = strings.Replace(log, usedTopic, canceledTopic.Hex(), 1)
	block := uint64(logBlock)
	receipt := fmt.Sprintf(`"result":{"transactionHash":%q,"status":"0x1","blockNumber":"0x%x","logs":[%s]}`, hash, block, log)
	authParams := fmt.Sprintf(`[{"to":%q,"data":"0xe94a0102%s%s"},"0x%x"]`, usdcHex, logPayerTopic[2:], logNonceHex[2:], block)
	reader := replay(t,
		baseSepoliaChainID,
		exchange{"eth_blockNumber", "[]", fmt.Sprintf(`"result":"0x%x"`, block+2)},
		exchange{"eth_getBlockByNumber", fmt.Sprintf(`["0x%x",false]`, block),
			fmt.Sprintf(`"result":{"number":"0x%x","timestamp":"0x1000"}`, block)},
		exchange{"eth_call", authParams, `"result":"0x` + strings.Repeat("00", 31) + `01"`},
		exchange{"eth_getTransactionReceipt", fmt.Sprintf(`[%q]`, hash), receipt},
		logQuery(block, block, `"result":[`+log+`]`),
	)
	row := reconcile.UnknownPayment{
		ID: "canceled", Payer: logPayer, Nonce: logNonce, ValidBefore: time.Unix(0x0fff, 0),
		StoredTxHash: hash.Hex(), LogFromBlock: &block,
	}
	repo := &fakeRepo{rows: []reconcile.UnknownPayment{row}}
	if err := reconcile.NewService(repo, reader, clock.NewFake(time.Unix(0x1001, 0)), nil).PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(repo.applied) != 1 || repo.applied[0].result.Event != "" || repo.applied[0].result.NextCheckAt.IsZero() {
		t.Fatalf("cancel must retain UNKNOWN and schedule a recheck: %+v", repo.applied)
	}
}

func TestReconcileRunStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := time.Unix(2000, 0)
	repo := &fakeRepo{onLoad: cancel}
	chain := &fakeChain{t: t}
	if err := reconcile.NewService(repo, chain, clock.NewFake(now), nil).Run(ctx); err != nil {
		t.Fatal(err)
	}
	if !repo.loadedAt.Equal(now) || chain.headReads != 0 || len(repo.applied) != 0 {
		t.Fatalf("worker did not stop after its first empty batch: %+v", repo)
	}
}

func TestReconcileUnavailableBlock(t *testing.T) {
	blockErr := errors.New("no confirmed block")
	repo := &fakeRepo{rows: []reconcile.UnknownPayment{{ID: "pending"}}}
	chain := &fakeChain{t: t, blockErr: blockErr}
	err := reconcile.NewService(repo, chain, clock.NewFake(time.Unix(2000, 0)), nil).PollOnce(t.Context())
	if !errors.Is(err, blockErr) || chain.authReads != 0 || len(repo.applied) != 0 {
		t.Fatalf("batch used an unavailable block: %v, applied=%+v", err, repo.applied)
	}
}
