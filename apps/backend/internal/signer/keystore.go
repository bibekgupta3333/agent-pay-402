package signer

import (
	"context"
	"slices"
	"sync"
)

// KeyStore persists sealed keys. The Postgres implementation arrives with the wallets migration.
type KeyStore interface {
	Get(ctx context.Context, agentID string) (EncryptedKey, error)
	Put(ctx context.Context, agentID string, key EncryptedKey) error
}

// MemoryKeyStore is an in-memory KeyStore for tests and local wiring. Safe for concurrent use.
type MemoryKeyStore struct {
	mu   sync.Mutex
	keys map[string]EncryptedKey
}

// NewMemoryKeyStore returns an empty store.
func NewMemoryKeyStore() *MemoryKeyStore { return &MemoryKeyStore{keys: make(map[string]EncryptedKey)} }

// Get returns the agent's sealed key or ErrKeyNotFound.
func (s *MemoryKeyStore) Get(_ context.Context, agentID string) (EncryptedKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[agentID]
	if !ok {
		return EncryptedKey{}, ErrKeyNotFound
	}
	return EncryptedKey{Address: k.Address, Sealed: slices.Clone(k.Sealed)}, nil
}

// Put stores the agent's sealed key. Overwriting is refused: replacing a funded wallet's key loses the funds.
func (s *MemoryKeyStore) Put(_ context.Context, agentID string, key EncryptedKey) error {
	if agentID == "" {
		return ErrEmptyAgentID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.keys[agentID]; ok {
		return ErrKeyExists
	}
	s.keys[agentID] = EncryptedKey{Address: key.Address, Sealed: slices.Clone(key.Sealed)}
	return nil
}
