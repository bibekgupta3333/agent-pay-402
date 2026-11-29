package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/signer"
)

// TxRunner runs fn in one transaction (D-31). *store.Store satisfies it.
type TxRunner interface {
	WithTx(ctx context.Context, fn func(pgx.Tx) error) error
}

// Created is the result of creating an agent: the agent and its API key, which is shown
// this once and never again (D-20).
type Created struct {
	Agent  Agent
	APIKey APIKey
}

// ServiceDeps are the Service's dependencies; all are required except Log.
type ServiceDeps struct {
	Tx        TxRunner
	Repo      *PostgresRepository
	MasterKey config.Secret // seals each wallet key (D-21)
	Clock     clock.Clock
	Rand      io.Reader // crypto/rand.Reader outside tests
	Log       *slog.Logger
}

// Service creates and manages agents.
type Service struct {
	tx        TxRunner
	repo      *PostgresRepository
	masterKey config.Secret
	clock     clock.Clock
	rand      io.Reader
	log       *slog.Logger
}

// NewService validates deps.
func NewService(d ServiceDeps) (*Service, error) {
	switch {
	case d.Tx == nil || d.Repo == nil:
		return nil, errors.New("agent.NewService: nil Tx or Repo")
	case d.Clock == nil || d.Rand == nil:
		return nil, errors.New("agent.NewService: nil Clock or Rand")
	case d.MasterKey.Len() != config.MasterKeySize:
		return nil, signer.ErrBadMasterKey
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{tx: d.Tx, repo: d.Repo, masterKey: d.MasterKey, clock: d.Clock, rand: d.Rand, log: d.Log}, nil
}

// Create makes an agent with its own wallet and API key in one transaction: the agent row,
// the key's SHA-256 and the sealed wallet key commit together or not at all (D-20, D-21,
// D-31). The plaintext key is returned once and never stored or logged.
func (s *Service) Create(ctx context.Context, name string) (Created, error) {
	if err := ValidateName(name); err != nil {
		return Created{}, err
	}
	now := s.clock.Now()
	id, err := ids.NewV7(now, s.rand)
	if err != nil {
		return Created{}, err
	}
	keyID, err := ids.NewV7(now, s.rand)
	if err != nil {
		return Created{}, err
	}
	var raw [KeyRandomBytes]byte
	if _, err := io.ReadFull(s.rand, raw[:]); err != nil {
		return Created{}, fmt.Errorf("api key randomness: %w", err)
	}
	key := NewAPIKey(raw)
	clear(raw[:])
	// The agent ID is the wallet key's AAD, so the ID exists before the key is sealed.
	_, sealed, err := signer.GenerateKey(s.masterKey, id)
	if err != nil {
		return Created{}, fmt.Errorf("generate wallet: %w", err)
	}

	var a Agent
	err = s.tx.WithTx(ctx, func(tx pgx.Tx) error {
		row := newAgent{ID: id, KeyID: keyID, Name: name, KeyHash: key.Hash(), KeyPrefix: key.DisplayPrefix(), Now: now}
		if err := s.repo.insert(ctx, tx, row); err != nil {
			return err
		}
		if err := signer.NewPostgresKeyStore(tx).Put(ctx, id, sealed); err != nil {
			return fmt.Errorf("store wallet: %w", err)
		}
		var err error
		a, err = s.repo.get(ctx, tx, id)
		return err
	})
	if err != nil {
		return Created{}, err
	}
	s.log.InfoContext(ctx, "agent created", "agent_id", a.ID, "name", a.Name,
		"wallet_address", a.WalletAddress, "key_prefix", key.DisplayPrefix())
	return Created{Agent: a, APIKey: key}, nil
}

// Get returns one agent, or ErrNotFound.
func (s *Service) Get(ctx context.Context, id string) (Agent, error) { return s.repo.Get(ctx, id) }

// List returns one page of agents, newest first.
func (s *Service) List(ctx context.Context, q ListQuery) (Page, error) { return s.repo.List(ctx, q) }

// SetStatus pauses or resumes an agent (D-20). ifMatch is the optional If-Match version.
func (s *Service) SetStatus(ctx context.Context, id string, st Status, ifMatch *int) (Agent, error) {
	a, err := s.repo.SetStatus(ctx, id, st, ifMatch, s.clock.Now())
	if err != nil {
		return Agent{}, err
	}
	s.log.InfoContext(ctx, "agent status set", "agent_id", a.ID, "status", string(a.Status), "version", a.Version)
	return a, nil
}
