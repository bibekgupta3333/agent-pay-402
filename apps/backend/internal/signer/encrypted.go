package signer

import (
	"context"
	"crypto/cipher"
	"fmt"
	"io"
	"log/slog"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
)

// EncryptedSigner signs with per-agent keys sealed under the master key (D-21, sandbox custodial, testnet only).
// A key is decrypted for one signature and zeroed right after.
type EncryptedSigner struct {
	keys KeyStore
	aead cipher.AEAD
	log  *slog.Logger
}

var _ Signer = (*EncryptedSigner)(nil)

// The signer holds the master key's AES schedule; printing it in any form shows nothing of it.
func (*EncryptedSigner) String() string               { return "EncryptedSigner{" + redacted + "}" }
func (s *EncryptedSigner) GoString() string           { return s.String() }
func (s *EncryptedSigner) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, s.String()) }
func (s *EncryptedSigner) LogValue() slog.Value       { return slog.StringValue(s.String()) }

// NewEncryptedSigner builds a signer over keys. masterKey must be 32 bytes (AES-256).
func NewEncryptedSigner(keys KeyStore, masterKey config.Secret, log *slog.Logger) (*EncryptedSigner, error) {
	aead, err := newAEAD(masterKey)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &EncryptedSigner{keys: keys, aead: aead, log: log}, nil
}

// Address returns the agent's wallet address without decrypting the key.
func (s *EncryptedSigner) Address(ctx context.Context, agentID string) (common.Address, error) {
	ek, err := s.keys.Get(ctx, agentID)
	if err != nil {
		return common.Address{}, fmt.Errorf("load key: %w", err)
	}
	return ek.Address, nil
}

// SignAuthorization signs the EIP-3009 authorization in req with the agent's key and returns r‖s‖v (v ∈ {27,28}).
func (s *EncryptedSigner) SignAuthorization(ctx context.Context, agentID string, req Request) ([]byte, error) {
	// D-21: refuse foreign networks, tokens and domains before the key is even loaded.
	if err := CheckAllowlist(req); err != nil {
		s.log.WarnContext(ctx, "signing refused", "agent_id", agentID, "err", err)
		return nil, err
	}
	if err := req.Authorization.Validate(); err != nil {
		return nil, err
	}
	ek, err := s.keys.Get(ctx, agentID)
	if err != nil {
		return nil, fmt.Errorf("load key: %w", err)
	}
	if req.Authorization.From != ek.Address {
		return nil, ErrWrongPayer
	}
	digest, err := evm.TypedDataHash(req.Domain, req.Authorization)
	if err != nil {
		return nil, fmt.Errorf("typed data hash: %w", err)
	}
	pk, err := open(s.aead, agentID, ek)
	if err != nil {
		return nil, err
	}
	sig, err := evm.SignDigest(digest, pk.k)
	if err != nil {
		return nil, err
	}
	s.log.InfoContext(ctx, "signed authorization", "agent_id", agentID, "address", ek.Address.Hex(),
		"nonce", common.Hash(req.Authorization.Nonce).Hex())
	return sig, nil
}
