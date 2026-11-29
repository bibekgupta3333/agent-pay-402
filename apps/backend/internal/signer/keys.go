package signer

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
)

const redacted = "[redacted]"

// gcmNonceSize is the standard 96-bit GCM nonce, random per encryption.
const gcmNonceSize = 12

// EncryptedKey is an agent's private key sealed with AES-256-GCM under the master key (D-21).
// Sealed is nonce(12) ‖ ciphertext ‖ tag; the agent ID is the additional authenticated data, so a row
// copied to another agent fails to decrypt. Only this form is ever stored.
type EncryptedKey struct {
	Address common.Address
	Sealed  []byte
}

// String prints the address only.
func (k EncryptedKey) String() string {
	return "EncryptedKey{" + k.Address.Hex() + " " + redacted + "}"
}

// GoString prints the address only.
func (k EncryptedKey) GoString() string { return k.String() }

// Format prints the address only, for every verb.
func (k EncryptedKey) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.String()) }

// LogValue logs the address only.
func (k EncryptedKey) LogValue() slog.Value {
	return slog.GroupValue(slog.String("address", k.Address.Hex()), slog.String("sealed", redacted))
}

// privateKey wraps a plaintext key so that no formatting path can print it. The byte buffers we own
// (decrypted plaintext, FromECDSA output) are cleared after use; the ecdsa.PrivateKey scalar itself cannot be
// zeroed portably (PrivateKey.D is deprecated in Go 1.26 and crypto/ecdsa keeps its own copy), so it is only
// kept for the duration of one signature and then dropped.
type privateKey struct{ k *ecdsa.PrivateKey }

func (privateKey) String() string               { return redacted }
func (privateKey) GoString() string             { return redacted }
func (privateKey) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, redacted) }
func (privateKey) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (privateKey) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// newAEAD builds AES-256-GCM from the master key; the revealed copy is zeroed before returning.
func newAEAD(masterKey config.Secret) (cipher.AEAD, error) {
	if masterKey.Len() != config.MasterKeySize {
		return nil, ErrBadMasterKey
	}
	raw := masterKey.Reveal()
	defer clear(raw)
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, ErrBadMasterKey
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("new gcm: %w", err)
	}
	return aead, nil
}

// seal encrypts plaintext with a fresh random nonce, binding it to agentID.
func seal(aead cipher.AEAD, agentID string, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, gcmNonceSize, gcmNonceSize+len(plaintext)+aead.Overhead())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("gcm nonce: %w", err)
	}
	return aead.Seal(nonce, nonce, plaintext, []byte(agentID)), nil
}

// open decrypts a sealed key for agentID and checks that it derives the stored address.
func open(aead cipher.AEAD, agentID string, ek EncryptedKey) (privateKey, error) {
	if len(ek.Sealed) < gcmNonceSize+aead.Overhead() {
		return privateKey{}, ErrDecrypt
	}
	raw, err := aead.Open(nil, ek.Sealed[:gcmNonceSize], ek.Sealed[gcmNonceSize:], []byte(agentID))
	if err != nil {
		return privateKey{}, ErrDecrypt // wrong master key, wrong agent, or tampered row
	}
	defer clear(raw)
	k, err := crypto.ToECDSA(raw)
	if err != nil {
		return privateKey{}, ErrDecrypt // never wrap: the cause could echo key bytes
	}
	if crypto.PubkeyToAddress(k.PublicKey) != ek.Address {
		return privateKey{}, fmt.Errorf("%w: key does not match stored address", ErrDecrypt)
	}
	return privateKey{k: k}, nil
}

// GenerateKey creates a new wallet for agentID and returns its address and the key sealed under masterKey.
// The plaintext key exists only inside this call (D-21).
func GenerateKey(masterKey config.Secret, agentID string) (common.Address, EncryptedKey, error) {
	if agentID == "" {
		return common.Address{}, EncryptedKey{}, ErrEmptyAgentID // the agent ID is the AAD; empty binds to nothing
	}
	aead, err := newAEAD(masterKey)
	if err != nil {
		return common.Address{}, EncryptedKey{}, err
	}
	k, err := crypto.GenerateKey()
	if err != nil {
		return common.Address{}, EncryptedKey{}, fmt.Errorf("generate key: %w", err)
	}
	raw := crypto.FromECDSA(k)
	defer clear(raw)
	sealed, err := seal(aead, agentID, raw)
	if err != nil {
		return common.Address{}, EncryptedKey{}, err
	}
	addr := crypto.PubkeyToAddress(k.PublicKey)
	return addr, EncryptedKey{Address: addr, Sealed: sealed}, nil
}
