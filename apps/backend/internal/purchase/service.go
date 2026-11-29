package purchase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/catalog"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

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
// A processor error or persistence error after processing leaves the durable state pending:
// retrying the key never invokes the processor a second time while the outcome is uncertain.
func (s *Service) Create(ctx context.Context, agentID, key string, req Request) (Payment, *UpstreamResponse, bool, error) {
	canonical, err := canonicalRequest(req)
	if err != nil {
		return Payment{}, nil, false, err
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
	hash := sha256.Sum256(append([]byte("POST/v1/purchases"), canonical...))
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
	if err != nil || replayed {
		return p, response, replayed, err
	}

	// The claim is committed before this side effect. An error here can mean the processor
	// completed but its reply was lost, so leave the record pending and never call it on replay.
	outcome, processErr := s.proc.Process(ctx, p, canonical)
	if processErr != nil || outcome.State != StateSettled || outcome.Response == nil ||
		outcome.Response.Status < 200 || outcome.Response.Status >= 300 {
		return p, nil, false, nil
	}
	if len(outcome.Response.Body) > 0 && !json.Valid(outcome.Response.Body) {
		return p, nil, false, nil
	}
	settledAt := s.clock.Now().UTC()
	updated, err := s.repo.Complete(ctx, agentID, p.ID, StateSettled, outcome.Response, outcome.Payer, outcome.TxHash, &settledAt)
	if err != nil {
		return p, nil, false, nil
	}
	return updated, outcome.Response, false, nil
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
	if p.State == StateSettled {
		return 200
	}
	return 202
}
