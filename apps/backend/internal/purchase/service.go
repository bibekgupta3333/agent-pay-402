package purchase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

const outcomePersistenceTimeout = 5 * time.Second

// Service coordinates durable idempotency and the injected processor.
type Service struct {
	repo    Repository
	catalog catalog.Repository
	proc    Processor
	clock   clock.Clock
	rand    io.Reader
}

// NewService validates the dependencies used by purchase orchestration.
func NewService(repo Repository, services catalog.Repository, proc Processor, c clock.Clock, rnd io.Reader) *Service {
	if repo == nil || services == nil || proc == nil || c == nil || rnd == nil {
		panic("purchase.NewService: nil dependency")
	}
	return &Service{repo: repo, catalog: services, proc: proc, clock: c, rand: rnd}
}

// Create claims key and stores the request before calling the processor (D-14, D-15).
// When processing returns without settlement proof, UNKNOWN is persisted before responding;
// while processing is active, same-key retries see the durable PENDING state.
func (s *Service) Create(ctx context.Context, agentID, key string, req Request) (Payment, *UpstreamResponse, bool, error) {
	canonical, err := canonicalRequest(req)
	if err != nil {
		return Payment{}, nil, false, err
	}
	hash := sha256.Sum256(append([]byte("POST/v1/purchases"), canonical...))
	if p, response, storedHash, found, err := s.repo.FindByKey(ctx, agentID, key); err != nil {
		return Payment{}, nil, false, err
	} else if found {
		return replayExisting(p, response, storedHash, hash)
	}
	service, err := s.catalog.Get(ctx, req.ServiceID)
	if errors.Is(err, catalog.ErrNotFound) {
		return Payment{}, nil, false, ErrNotFound
	}
	if err != nil {
		return Payment{}, nil, false, fmt.Errorf("get purchase service: %w", err)
	}
	amount := service.Price
	if req.MaxAmount != "" {
		maxAmount, parseErr := money.ParseUnitsPositive(req.MaxAmount)
		if parseErr != nil {
			return Payment{}, nil, false, ErrInvalidRequest
		}
		if amount > maxAmount {
			return Payment{}, nil, false, ErrPriceExceedsMax
		}
	}
	now := s.clock.Now().UTC()
	id, err := ids.NewV7(now, s.rand)
	if err != nil {
		return Payment{}, nil, false, fmt.Errorf("purchase id: %w", err)
	}
	p := Payment{
		ID: id, AgentID: agentID, ServiceID: service.ID, State: StatePending,
		Amount: amount, Network: service.Network, Asset: service.Asset,
		PayTo: service.PayTo, CreatedAt: now,
	}
	p, response, replayed, err := s.repo.Create(ctx, p, key, hash, canonical)
	if err != nil {
		return Payment{}, nil, false, err
	}
	if replayed {
		return replayExisting(p, response, hash, hash)
	}

	// The claim is committed before this side effect. Until the processor returns, PENDING marks
	// the in-flight request. An ambiguous result is persisted as UNKNOWN before the reply.
	outcome, processErr := s.proc.Process(ctx, p, canonical)
	// Finish the durable claim even if the caller disconnects while the processor is running.
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), outcomePersistenceTimeout)
	defer cancel()
	if processErr != nil && outcome.State == "" {
		// No signed authorization was sent, so no payment can have been submitted. Remove the
		// durable claim to allow a safe retry with the same Idempotency-Key.
		if err := s.repo.Abort(persistCtx, agentID, p.ID); err != nil {
			return Payment{}, nil, false, fmt.Errorf("release unsubmitted purchase: %w", err)
		}
		return Payment{}, nil, false, processErr
	}
	if processErr != nil || outcome.State != StateSettled {
		return s.markUnknown(persistCtx, agentID, p.ID, outcome.Payer, outcome.TxHash)
	}
	if outcome.Response != nil {
		if outcome.Response.Status < 200 || outcome.Response.Status >= 300 {
			outcome.Response = nil
		} else if len(outcome.Response.Body) > 0 && !json.Valid(outcome.Response.Body) {
			response := *outcome.Response
			response.Body = nil
			outcome.Response = &response
		}
	}
	settledAt := s.clock.Now().UTC()
	updated, err := s.repo.Complete(persistCtx, agentID, p.ID, StateSettled, outcome.Response, outcome.Payer, outcome.TxHash, &settledAt)
	if err != nil {
		// The settlement may have succeeded even if its database acknowledgement was lost.
		// Best effort records that uncertainty; MarkUnknown is conditional on PENDING, so an
		// already-committed SETTLED result is preserved.
		if unknown, _, _, markErr := s.markUnknown(persistCtx, agentID, p.ID, outcome.Payer, outcome.TxHash); markErr == nil {
			return unknown, nil, false, nil
		} else {
			return Payment{}, nil, false, errors.Join(fmt.Errorf("persist purchase settlement: %w", err), markErr)
		}
	}
	return updated, outcome.Response, false, nil
}

func replayExisting(p Payment, response *UpstreamResponse, storedHash, requestHash [32]byte) (Payment, *UpstreamResponse, bool, error) {
	if storedHash != requestHash {
		return Payment{}, nil, false, ErrIdempotencyConflict
	}
	switch p.State {
	case StatePending:
		return Payment{}, nil, false, ErrRequestInProgress
	case StateUnknown, StateSettled:
		return p, response, true, nil
	default:
		return Payment{}, nil, false, fmt.Errorf("unexpected stored purchase state %q", p.State)
	}
}

func (s *Service) markUnknown(ctx context.Context, agentID, id string, payer, txHash *string) (Payment, *UpstreamResponse, bool, error) {
	updated, err := s.repo.MarkUnknown(ctx, agentID, id, payer, txHash, s.clock.Now().UTC())
	if err != nil {
		return Payment{}, nil, false, fmt.Errorf("persist unknown purchase outcome: %w", err)
	}
	return updated, nil, false, nil
}

// Get returns a purchase only when it belongs to agentID.
func (s *Service) Get(ctx context.Context, agentID, id string) (Payment, *UpstreamResponse, error) {
	if !ids.Valid(id) {
		return Payment{}, nil, ErrNotFound
	}
	return s.repo.Get(ctx, agentID, id)
}

// canonicalRequest validates the public body and serializes nested request JSON deterministically.
func canonicalRequest(req Request) ([]byte, error) {
	if !ids.Valid(req.ServiceID) {
		return nil, ErrInvalidRequest
	}
	if len(req.Request) == 0 {
		req.Request = json.RawMessage("null") // The API permits an omitted request body.
	} else {
		var requestValue any
		decoder := json.NewDecoder(bytes.NewReader(req.Request))
		decoder.UseNumber()
		if err := decoder.Decode(&requestValue); err != nil {
			return nil, ErrInvalidRequest
		}
		if _, ok := requestValue.(map[string]any); !ok {
			return nil, ErrInvalidRequest
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			return nil, ErrInvalidRequest
		}
		canonicalInner, err := json.Marshal(requestValue)
		if err != nil {
			return nil, ErrInvalidRequest
		}
		req.Request = canonicalInner
	}
	if req.MaxAmount != "" {
		if _, err := money.ParseUnitsPositive(req.MaxAmount); err != nil {
			return nil, ErrInvalidRequest
		}
	}
	return json.Marshal(req)
}

// KeyValid implements the D-15 printable ASCII key grammar.
func KeyValid(key string) bool {
	if len(key) < 1 || len(key) > 128 {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

// HTTPStatus maps the durable payment state to its response status.
func (p Payment) HTTPStatus() int {
	if p.State == StateSettled || p.State == StateDenied || p.State == StateFailed {
		return 200
	}
	return 202
}
