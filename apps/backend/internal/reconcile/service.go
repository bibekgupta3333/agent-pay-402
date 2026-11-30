package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

const (
	pollInterval = 10 * time.Second
	batchSize    = 100
)

// Chain supplies confirmed chain evidence for the reconciler. A nonzero settlement
// hash must come from a matching AuthorizationUsed event at or before the supplied block.
type Chain interface {
	AuthorizationReader
	ConfirmedBlock(ctx context.Context) (Block, error)
	FindSettlementTx(ctx context.Context, payer common.Address, nonce [32]byte, storedTx string, fromBlock *uint64, toBlock uint64) (common.Hash, error)
}

var _ Chain = (*RPCReader)(nil)

// UnknownPayment contains the persisted authorization and the row version loaded with it.
// ValidBefore is the expiry from the signed authorization. LogFromBlock is an
// optional lower bound for finding the submitted authorization on chain.
type UnknownPayment struct {
	ID           string
	Version      int64
	Payer        common.Address
	Nonce        [32]byte
	ValidBefore  time.Time
	StoredTxHash string
	LogFromBlock *uint64
}

// Result is a reconciliation attempt. An empty Event keeps the reservation and schedules
// another check. A terminal event has a zero NextCheckAt.
type Result struct {
	Event       payment.Event
	TxHash      common.Hash
	CheckedAt   time.Time
	NextCheckAt time.Time
	AuthState   *bool
	ReadError   error
}

// Repository supplies due UNKNOWN rows. Apply must atomically check that the row
// is still UNKNOWN at the loaded version, and silently skip a stale row. For
// chain_used it settles the reservation with TxHash. For chain_expired_unused it
// fails the payment and releases the reservation. Otherwise it records the next check.
type Repository interface {
	LoadDue(ctx context.Context, now time.Time, limit int) ([]UnknownPayment, error)
	Apply(ctx context.Context, id string, version int64, result Result) error
}

// Service polls UNKNOWN payments and delegates all writes to its repository.
type Service struct {
	repo  Repository
	chain Chain
	clock clock.Clock
	log   *slog.Logger
	wake  chan struct{}
}

// NewService creates an independent reconciliation worker. A nil logger uses slog.Default.
func NewService(repo Repository, chain Chain, clk clock.Clock, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{repo: repo, chain: chain, clock: clk, log: log, wake: make(chan struct{}, 1)}
}

// Notify requests an immediate poll from the running reconciler.
func (s *Service) Notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run checks immediately, after notifications, and every ten seconds.
// Batch errors are logged so transient failures do not stop the worker.
func (s *Service) Run(ctx context.Context) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for ctx.Err() == nil {
		if err := s.PollOnce(ctx); err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "reconciliation batch failed", slog.Any("error", err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-s.wake:
		}
	}
	return nil
}

// PollOnce checks one batch against a common confirmed block. A per-payment
// error leaves that row inconclusive and allows other due rows to be checked.
func (s *Service) PollOnce(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := s.clock.Now()
	rows, err := s.repo.LoadDue(ctx, now, batchSize)
	if err != nil {
		return fmt.Errorf("load due UNKNOWN payments: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}

	block, err := s.chain.ConfirmedBlock(ctx)
	if err != nil {
		return fmt.Errorf("read reconciliation block: %w", err)
	}
	var errs []error
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		result := s.check(ctx, row, block)
		result.CheckedAt = s.clock.Now()
		if result.Event == "" {
			result.NextCheckAt = result.CheckedAt.Add(pollInterval)
		}
		if result.ReadError != nil {
			errs = append(errs, fmt.Errorf("check payment %s: %w", row.ID, result.ReadError))
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if err := s.repo.Apply(ctx, row.ID, row.Version, result); err != nil {
			errs = append(errs, fmt.Errorf("apply reconciliation for payment %s: %w", row.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) check(ctx context.Context, row UnknownPayment, block Block) Result {
	if row.Payer == (common.Address{}) {
		return Result{ReadError: errors.New("invalid persisted authorization payer")}
	}
	if row.ValidBefore.IsZero() || block.Timestamp.IsZero() {
		return Result{ReadError: errors.New("missing authorization expiry or confirmed block timestamp")}
	}
	used, err := s.chain.AuthorizationState(ctx, row.Payer, row.Nonce, &block.Number)
	if err != nil {
		return Result{ReadError: err}
	}
	result := Result{AuthState: &used}
	if !used {
		if !block.Timestamp.Before(row.ValidBefore) {
			result.Event = payment.EventChainExpiredUnused
		}
		return result
	}

	// ERC-3009 returns true for both transfer and cancellation. A missing
	// AuthorizationUsed event is inconclusive even when the window has expired.
	hash, err := s.chain.FindSettlementTx(ctx, row.Payer, row.Nonce, row.StoredTxHash, row.LogFromBlock, block.Number)
	result.ReadError = err
	if err == nil && hash != (common.Hash{}) {
		result.Event = payment.EventChainUsed
		result.TxHash = hash
	}
	return result
}
