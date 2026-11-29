package signer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
)

// keyVersion is the master-key generation every wallet is sealed under. A rotated master key
// would bump it; rows of another version are refused rather than tried with the wrong key.
const keyVersion = 1

// gcmTagSize is the AES-GCM authentication tag appended to every ciphertext.
const gcmTagSize = 16

// Querier is what PostgresKeyStore runs on: a *pgxpool.Pool, or a pgx.Tx when the wallet must
// be written in the same transaction as its agent.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PostgresKeyStore keeps each agent's sealed key in the wallets table (D-21). Only the
// ciphertext, its GCM nonce and the address are stored; the plaintext key never reaches
// Postgres. Agent IDs are UUIDs; anything else is ErrKeyNotFound without a query.
type PostgresKeyStore struct {
	db Querier
}

var _ KeyStore = (*PostgresKeyStore)(nil)

// NewPostgresKeyStore panics on a nil Querier (a wiring bug).
func NewPostgresKeyStore(db Querier) *PostgresKeyStore {
	if db == nil {
		panic("signer.NewPostgresKeyStore: nil Querier")
	}
	return &PostgresKeyStore{db: db}
}

// Get returns the agent's sealed key, or ErrKeyNotFound.
func (s *PostgresKeyStore) Get(ctx context.Context, agentID string) (EncryptedKey, error) {
	if !ids.Valid(agentID) {
		return EncryptedKey{}, ErrKeyNotFound
	}
	var (
		addr      string
		ct, nonce []byte
		version   int
	)
	err := s.db.QueryRow(ctx,
		`SELECT address, encrypted_key, key_nonce, key_version FROM wallets WHERE agent_id = $1`, agentID,
	).Scan(&addr, &ct, &nonce, &version)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return EncryptedKey{}, ErrKeyNotFound
	case err != nil:
		return EncryptedKey{}, fmt.Errorf("load wallet: %w", err) // pgx errors never carry row data
	case version != keyVersion:
		return EncryptedKey{}, fmt.Errorf("wallet key_version %d: %w", version, ErrDecrypt)
	case !common.IsHexAddress(addr) || len(nonce) != gcmNonceSize:
		return EncryptedKey{}, fmt.Errorf("malformed wallet row: %w", ErrDecrypt)
	}
	return EncryptedKey{Address: common.HexToAddress(addr), Sealed: slices.Concat(nonce, ct)}, nil
}

// Put stores the agent's sealed key. The agent row must already exist (same transaction when
// s runs on a pgx.Tx). Overwriting is refused with ErrKeyExists: replacing a funded wallet's
// key loses the funds.
func (s *PostgresKeyStore) Put(ctx context.Context, agentID string, key EncryptedKey) error {
	if agentID == "" {
		return ErrEmptyAgentID
	}
	if !ids.Valid(agentID) {
		return fmt.Errorf("agent id is not a UUID: %w", ErrKeyNotFound)
	}
	if len(key.Sealed) < gcmNonceSize+gcmTagSize {
		return fmt.Errorf("sealed key too short: %w", ErrDecrypt)
	}
	// Sealed is nonce ‖ ciphertext ‖ tag (keys.go); the table keeps the nonce in its own column.
	tag, err := s.db.Exec(ctx, `
INSERT INTO wallets (agent_id, address, encrypted_key, key_nonce, key_version)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (agent_id) DO NOTHING`,
		agentID, strings.ToLower(key.Address.Hex()), key.Sealed[gcmNonceSize:], key.Sealed[:gcmNonceSize], keyVersion)
	if err != nil {
		return fmt.Errorf("insert wallet: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrKeyExists
	}
	return nil
}
