package purchase

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/failpoint"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/idempotency"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

const minimumSubmissionWindow = 30 * time.Second

// PolicyDeniedError carries the stable reason for a rejected policy check.
type PolicyDeniedError struct{ Reason string }

func (e PolicyDeniedError) Error() string { return "purchase denied by spending policy" }

// FinancialRecord contains work that can be recovered after the lease owner exits.
type FinancialRecord struct {
	Payment
	Version  int
	Request  json.RawMessage
	Prepared *PreparedAuthorization
	Signed   string
	Response *UpstreamResponse
	// SubmissionBlock is the confirmed lower bound captured for the next send.
	SubmissionBlock *uint64
}

// FinancialStore commits each change before returning so the service can safely
// perform the next side effect.
type FinancialStore interface {
	CreatePayment(context.Context, FinancialRecord, string, string) (FinancialRecord, error)
	LoadPayment(context.Context, string, string) (FinancialRecord, error)
	ReservePayment(context.Context, FinancialRecord) (FinancialRecord, error)
	SavePreparation(context.Context, FinancialRecord, PreparedAuthorization) (FinancialRecord, error)
	SaveSignature(context.Context, FinancialRecord, string) (FinancialRecord, error)
	MarkSubmitted(context.Context, FinancialRecord, string, string) (FinancialRecord, error)
	FinishPayment(context.Context, FinancialRecord, payment.Event, Outcome, string, string) (FinancialRecord, error)
}

type stagedGateway interface {
	Prepare(context.Context, Payment, json.RawMessage) (PreparedAuthorization, error)
	Sign(context.Context, Payment, PreparedAuthorization) (string, error)
	PrepareSubmission(context.Context, Payment, json.RawMessage, string) (func() (Outcome, error), error)
}

type keyStore interface {
	Begin(context.Context, string, string, [32]byte) (idempotency.Claim, error)
	ReleaseUnattached(context.Context, string, string, string) error
	Recoverable(context.Context, int) ([]idempotency.RecoveryKey, error)
}

// FinancialService coordinates budget reservations, durable authorizations and payment submission.
type FinancialService struct {
	store   FinancialStore
	keys    keyStore
	legacy  Repository
	catalog catalog.Repository
	gateway stagedGateway
	clock   clock.Clock
	rand    io.Reader

	submissionBlock func(context.Context) (uint64, error)
}

func NewFinancialService(store FinancialStore, keys keyStore, legacy Repository, services catalog.Repository, gateway stagedGateway, c clock.Clock, rnd io.Reader) *FinancialService {
	return &FinancialService{store: store, keys: keys, legacy: legacy, catalog: services, gateway: gateway, clock: c, rand: rnd}
}

// SetSubmissionBlockReader supplies the chain lower bound used before each paid send.
// Set it before serving purchases or recovering signed payments.
func (s *FinancialService) SetSubmissionBlockReader(read func(context.Context) (uint64, error)) {
	s.submissionBlock = read
}

// Create preserves the behavior of keys created by the M1 API before claiming a new key.
func (s *FinancialService) Create(ctx context.Context, agentID, key string, req Request) (Payment, *UpstreamResponse, bool, error) {
	canonical, err := canonicalRequest(req)
	if err != nil {
		return Payment{}, nil, false, err
	}
	hash := sha256.Sum256(append([]byte("POST/v1/purchases"), canonical...))
	if p, response, storedHash, found, err := s.legacy.FindByKey(ctx, agentID, key); err != nil {
		return Payment{}, nil, false, err
	} else if found {
		return replayExisting(p, response, storedHash, hash)
	}
	key = "purchase/" + key
	claim, err := s.keys.Begin(ctx, agentID, key, hash)
	switch {
	case errors.Is(err, idempotency.ErrConflict):
		return Payment{}, nil, false, ErrIdempotencyConflict
	case errors.Is(err, idempotency.ErrInProgress):
		if claim.PaymentID != "" {
			record, loadErr := s.store.LoadPayment(ctx, agentID, claim.PaymentID)
			if loadErr != nil {
				return Payment{}, nil, false, loadErr
			}
			switch record.State {
			case StateUnknown, StateSettled, StateFailed, StateDenied:
				// Reconciliation may commit between checking the lease and loading the payment.
				return financialReply(record.Payment, record.Response, true)
			}
		}
		return Payment{}, nil, false, ErrRequestInProgress
	case err != nil:
		return Payment{}, nil, false, err
	}
	if claim.Replay != nil {
		var result Envelope
		if err := json.Unmarshal(claim.Replay.Body, &result); err != nil {
			return Payment{}, nil, false, fmt.Errorf("decode stored purchase response: %w", err)
		}
		return financialReply(result.Payment, result.Response, true)
	}

	var record FinancialRecord
	if claim.PaymentID == "" {
		record, err = s.start(ctx, agentID, key, claim.LeaseToken, req, canonical)
		if err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), outcomePersistenceTimeout)
			defer cancel()
			if cleanupErr := s.keys.ReleaseUnattached(cleanupCtx, agentID, key, claim.LeaseToken); cleanupErr != nil {
				return Payment{}, nil, false, errors.Join(err, cleanupErr)
			}
			return Payment{}, nil, false, err
		}
	} else {
		record, err = s.store.LoadPayment(ctx, agentID, claim.PaymentID)
		if err != nil {
			return Payment{}, nil, false, err
		}
	}
	record, err = s.advance(ctx, record, key, claim.LeaseToken)
	if err != nil {
		return Payment{}, nil, false, err
	}
	return financialReply(record.Payment, record.Response, claim.PaymentID != "")
}

func (s *FinancialService) start(ctx context.Context, agentID, key, token string, req Request, canonical []byte) (FinancialRecord, error) {
	service, err := s.catalog.Get(ctx, req.ServiceID)
	if errors.Is(err, catalog.ErrNotFound) {
		return FinancialRecord{}, ErrNotFound
	}
	if err != nil {
		return FinancialRecord{}, err
	}
	if req.MaxAmount != "" {
		maximum, err := money.ParseUnitsPositive(req.MaxAmount)
		if err != nil {
			return FinancialRecord{}, ErrInvalidRequest
		}
		if service.Price > maximum {
			return FinancialRecord{}, ErrPriceExceedsMax
		}
	}
	now := s.clock.Now().UTC()
	id, err := ids.NewV7(now, s.rand)
	if err != nil {
		return FinancialRecord{}, err
	}
	view := Payment{ID: id, AgentID: agentID, ServiceID: service.ID, Amount: service.Price,
		Network: service.Network, Asset: service.Asset, PayTo: service.PayTo, CreatedAt: now}
	return s.store.CreatePayment(ctx, FinancialRecord{Payment: view, Request: canonical}, key, token)
}

func (s *FinancialService) advance(ctx context.Context, record FinancialRecord, key, token string) (FinancialRecord, error) {
	for {
		var err error
		switch payment.State(record.State) {
		case payment.StateCreated:
			previous := record
			record, err = s.store.ReservePayment(ctx, record)
			var denied PolicyDeniedError
			if errors.As(err, &denied) {
				return s.finish(ctx, previous, payment.EventPolicyDeny, Outcome{Reason: denied.Reason}, key, token)
			}
			if errors.Is(err, budget.ErrInsufficientBudget) {
				return s.finish(ctx, previous, payment.EventInsufficientBudget, Outcome{}, key, token)
			}
			if err == nil {
				failpoint.Inject("purchase.after_reserve_commit")
			}
		case payment.StateReserved:
			record, err = s.signReserved(ctx, record, key, token)
			if err == nil && payment.State(record.State) == payment.StateSigned {
				failpoint.Inject("purchase.after_signed_commit")
			}
		case payment.StateSigned:
			return s.submitSigned(ctx, record, key, token)
		case payment.StateSubmitted:
			// Acquiring this record after its lease expires cannot prove that the old call
			// stopped before settlement. Preserve the hold and let reconciliation decide.
			return s.finish(ctx, record, payment.EventOutcomeUnknown, Outcome{}, key, token)
		case payment.StateUnknown, payment.StateDenied, payment.StateFailed, payment.StateSettled:
			return record, nil
		default:
			return FinancialRecord{}, fmt.Errorf("unsupported durable payment state %q", record.State)
		}
		if err != nil {
			return FinancialRecord{}, err
		}
	}
}

func (s *FinancialService) signReserved(ctx context.Context, record FinancialRecord, key, token string) (FinancialRecord, error) {
	if record.Prepared == nil {
		prepared, err := s.gateway.Prepare(ctx, record.Payment, record.Request)
		if err != nil {
			return s.handlePreSubmissionError(ctx, record, err, key, token)
		}
		record, err = s.store.SavePreparation(ctx, record, prepared)
		if err != nil {
			return FinancialRecord{}, err
		}
	}
	if !s.hasSubmissionWindow(record) {
		return s.finish(ctx, record, payment.EventAbandon, Outcome{}, key, token)
	}
	header, err := s.gateway.Sign(ctx, record.Payment, *record.Prepared)
	if err != nil {
		return s.handlePreSubmissionError(ctx, record, err, key, token)
	}
	return s.store.SaveSignature(ctx, record, header)
}

// Only explicit permanent errors can end a purchase before submission. A worker
// deadline, disconnected client, or temporary dependency failure leaves it recoverable.
func (s *FinancialService) handlePreSubmissionError(ctx context.Context, record FinancialRecord, err error, key, token string) (FinancialRecord, error) {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		!errors.Is(err, errPermanentPurchaseStage) {
		return FinancialRecord{}, err
	}
	return s.finish(ctx, record, payment.EventAbandon, Outcome{}, key, token)
}

func (s *FinancialService) hasSubmissionWindow(record FinancialRecord) bool {
	return record.Prepared != nil &&
		time.Unix(record.Prepared.Authorization.ValidBefore, 0).Sub(s.clock.Now()) >= minimumSubmissionWindow
}

func (s *FinancialService) submitSigned(ctx context.Context, record FinancialRecord, key, token string) (FinancialRecord, error) {
	if !s.hasSubmissionWindow(record) {
		return s.finish(ctx, record, payment.EventAbandon, Outcome{}, key, token)
	}
	send, err := s.gateway.PrepareSubmission(ctx, record.Payment, record.Request, record.Signed)
	if err != nil {
		return s.handlePreSubmissionError(ctx, record, err, key, token)
	}
	if s.submissionBlock != nil {
		block, err := s.submissionBlock(ctx)
		if err != nil {
			return s.handlePreSubmissionError(ctx, record, fmt.Errorf("capture submission block: %w", err), key, token)
		}
		record.SubmissionBlock = &block
	}
	if err := ctx.Err(); err != nil {
		return FinancialRecord{}, err
	}
	if !s.hasSubmissionWindow(record) {
		return s.finish(ctx, record, payment.EventAbandon, Outcome{}, key, token)
	}
	submitted, err := s.store.MarkSubmitted(ctx, record, key, token)
	if err != nil {
		return FinancialRecord{}, err
	}
	failpoint.Inject("purchase.after_submitted_commit")
	outcome, submitErr := send()
	if submitErr == nil && outcome.State == StateSettled {
		failpoint.Inject("purchase.after_response_before_commit")
		return s.finish(ctx, submitted, payment.EventSettleOK, outcome, key, token)
	}
	if submitErr == nil && outcome.State == StateFailed {
		return s.finish(ctx, submitted, payment.EventSettleRejected, outcome, key, token)
	}
	return s.finish(ctx, submitted, payment.EventOutcomeUnknown, outcome, key, token)
}

func (s *FinancialService) finish(ctx context.Context, record FinancialRecord, event payment.Event, outcome Outcome, key, token string) (FinancialRecord, error) {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), outcomePersistenceTimeout)
	defer cancel()
	return s.store.FinishPayment(persistCtx, record, event, outcome, key, token)
}

func financialReply(p Payment, response *UpstreamResponse, replayed bool) (Payment, *UpstreamResponse, bool, error) {
	switch payment.State(p.State) {
	case payment.StateDenied:
		if p.DenialReason != nil && *p.DenialReason != string(payment.EventInsufficientBudget) {
			return p, response, replayed, PolicyDeniedError{Reason: *p.DenialReason}
		}
		return p, response, replayed, budget.ErrInsufficientBudget
	case payment.StateFailed:
		return p, response, replayed, ErrPaymentFailed
	default:
		return p, response, replayed, nil
	}
}

func (s *FinancialService) Get(ctx context.Context, agentID, id string) (Payment, *UpstreamResponse, error) {
	if !ids.Valid(id) {
		return Payment{}, nil, ErrNotFound
	}
	record, err := s.store.LoadPayment(ctx, agentID, id)
	if errors.Is(err, ErrNotFound) {
		return s.legacy.Get(ctx, agentID, id)
	}
	return record.Payment, record.Response, err
}

// Recover resumes a bounded batch of expired leases. A submitted payment
// becomes unknown without another HTTP attempt.
func (s *FinancialService) Recover(ctx context.Context) error {
	keys, err := s.keys.Recoverable(ctx, 4)
	if err != nil {
		return err
	}
	var failures error
	for _, key := range keys {
		if ctx.Err() != nil {
			return errors.Join(failures, ctx.Err())
		}
		claim, err := s.keys.Begin(ctx, key.AgentID, key.Key, key.Hash)
		if errors.Is(err, idempotency.ErrInProgress) {
			continue
		}
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if claim.PaymentID == "" || claim.Replay != nil {
			continue
		}
		row, err := s.store.LoadPayment(ctx, key.AgentID, claim.PaymentID)
		if err == nil {
			_, err = s.advance(ctx, row, key.Key, claim.LeaseToken)
		}
		failures = errors.Join(failures, err)
	}
	return failures
}
