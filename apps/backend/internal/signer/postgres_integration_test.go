//go:build integration

package signer

import (
	"bytes"
	"context"
	"crypto/cipher"
	"errors"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const (
	pgAgentA = "0193a0a0-0000-7000-8000-00000000000a"
	pgAgentB = "0193a0a0-0000-7000-8000-00000000000b"
)

// insertAgent adds a bare agents row so the wallets foreign key is satisfied.
func insertAgent(t *testing.T, pool *pgxpool.Pool, id, name string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO agents (id, name) VALUES ($1, $2)`, id, name); err != nil {
		t.Fatal(err)
	}
}

// TestPostgresKeyStoreRoundTrip: a key sealed, stored in Postgres and loaded back signs an
// authorization that recovers to the wallet address; the row holds only ciphertext (D-21).
func TestPostgresKeyStoreRoundTrip(t *testing.T) {
	pool := storetest.MigratedDB(t)
	insertAgent(t, pool, pgAgentA, "a")
	ks, mk := NewPostgresKeyStore(pool), masterKey(7)
	addr := newWallet(t, ks, mk, pgAgentA)

	s := newSigner(t, ks, mk, nil)
	if got, err := s.Address(t.Context(), pgAgentA); err != nil || got != addr {
		t.Fatalf("Address = %s, %v; want %s", got.Hex(), err, addr.Hex())
	}
	req := request(t, addr)
	sig, err := s.SignAuthorization(t.Context(), pgAgentA, req)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := evm.TypedDataHash(req.Domain, req.Authorization)
	if err != nil {
		t.Fatal(err)
	}
	if signer, err := evm.RecoverSigner(digest, sig); err != nil || signer != addr {
		t.Fatalf("recovered %s, %v; want %s", signer.Hex(), err, addr.Hex())
	}

	// The row: lowercase address, 12-byte nonce, ciphertext+tag only (32-byte key + 16-byte tag).
	var dbAddr string
	var ct, nonce []byte
	if err := pool.QueryRow(t.Context(), `SELECT address, encrypted_key, key_nonce FROM wallets WHERE agent_id = $1`,
		pgAgentA).Scan(&dbAddr, &ct, &nonce); err != nil {
		t.Fatal(err)
	}
	if dbAddr != strings.ToLower(addr.Hex()) || len(nonce) != 12 || len(ct) != 32+16 {
		t.Fatalf("wallet row: address %s, nonce %d bytes, ciphertext %d bytes", dbAddr, len(nonce), len(ct))
	}
	ek, err := ks.Get(t.Context(), pgAgentA)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := open(mustAEAD(t, mk), pgAgentA, ek)
	if err != nil {
		t.Fatal(err)
	}
	if raw := pkBytes(pk); bytes.Contains(ct, raw) || bytes.Contains(nonce, raw) {
		t.Fatal("the plaintext key is stored in Postgres")
	}
}

func TestPostgresKeyStoreErrors(t *testing.T) {
	pool := storetest.MigratedDB(t)
	insertAgent(t, pool, pgAgentA, "a")
	ks, mk := NewPostgresKeyStore(pool), masterKey(7)
	newWallet(t, ks, mk, pgAgentA)
	ctx := t.Context()

	// Overwrite refused.
	_, ek, err := GenerateKey(mk, pgAgentA)
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Put(ctx, pgAgentA, ek); !errors.Is(err, ErrKeyExists) {
		t.Fatalf("overwrite: err = %v, want ErrKeyExists", err)
	}
	// Unknown and malformed agents.
	for _, id := range []string{pgAgentB, "agent-a", ""} {
		if _, err := ks.Get(ctx, id); !errors.Is(err, ErrKeyNotFound) {
			t.Errorf("Get(%q): err = %v, want ErrKeyNotFound", id, err)
		}
	}
	// No agents row: the foreign key refuses an orphan wallet.
	if err := ks.Put(ctx, pgAgentB, ek); err == nil || errors.Is(err, ErrKeyExists) {
		t.Fatalf("orphan wallet: err = %v, want a foreign-key error", err)
	}
	// A row copied to another agent does not decrypt: the agent ID is the AAD.
	insertAgent(t, pool, pgAgentB, "b")
	if _, err := pool.Exec(ctx, `
INSERT INTO wallets (agent_id, address, encrypted_key, key_nonce)
SELECT $1, '0x' || repeat('0', 40), encrypted_key, key_nonce FROM wallets WHERE agent_id = $2`, pgAgentB, pgAgentA); err != nil {
		t.Fatal(err)
	}
	stolen, err := ks.Get(ctx, pgAgentB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(mustAEAD(t, mk), pgAgentB, stolen); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("copied row: err = %v, want ErrDecrypt", err)
	}
	// A row sealed under another master-key generation is refused, not tried with this key.
	if _, err := pool.Exec(ctx, `UPDATE wallets SET key_version = 2 WHERE agent_id = $1`, pgAgentA); err != nil {
		t.Fatal(err)
	}
	if _, err := ks.Get(ctx, pgAgentA); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("key_version 2: err = %v, want ErrDecrypt", err)
	}
}

// TestPostgresKeyStoreInTx: on a pgx.Tx the wallet commits or rolls back with its agent.
func TestPostgresKeyStoreInTx(t *testing.T) {
	pool := storetest.MigratedDB(t)
	st, mk := store.New(pool), masterKey(7)
	_, ek, err := GenerateKey(mk, pgAgentA)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err = st.WithTx(t.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `INSERT INTO agents (id, name) VALUES ($1, 'a')`, pgAgentA); err != nil {
			return err
		}
		if err := NewPostgresKeyStore(tx).Put(t.Context(), pgAgentA, ek); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("WithTx err = %v", err)
	}
	if _, err := NewPostgresKeyStore(pool).Get(context.Background(), pgAgentA); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("rolled-back wallet: err = %v, want ErrKeyNotFound", err)
	}
}

func mustAEAD(t *testing.T, mk config.Secret) cipher.AEAD {
	t.Helper()
	aead, err := newAEAD(mk)
	if err != nil {
		t.Fatal(err)
	}
	return aead
}

func pkBytes(pk privateKey) []byte { return crypto.FromECDSA(pk.k) }
