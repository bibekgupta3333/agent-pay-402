package signer

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
)

const agentA = "agent-a"

func masterKey(b byte) config.Secret {
	return config.NewSecret(bytes.Repeat([]byte{b}, config.MasterKeySize))
}

// newWallet generates a key for agentID under mk and stores it.
func newWallet(t *testing.T, store KeyStore, mk config.Secret, agentID string) common.Address {
	t.Helper()
	addr, ek, err := GenerateKey(mk, agentID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(t.Context(), agentID, ek); err != nil {
		t.Fatal(err)
	}
	return addr
}

// request returns a valid Base Sepolia USDC signing request paying from `from`.
func request(t *testing.T, from common.Address) Request {
	t.Helper()
	now := time.Unix(1_800_000_000, 0)
	a, err := evm.BuildAuthorization(from, common.HexToAddress("0x209693Bc6afc0C5328bA36FaF03C514EF312287C"),
		10_000, now, now.Add(120*time.Second), [32]byte{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	return Request{
		Network:       evm.BaseSepoliaNetwork,
		Asset:         common.HexToAddress(evm.BaseSepoliaUSDC),
		Domain:        evm.BaseSepoliaUSDCDomain(),
		Authorization: a,
	}
}

func newSigner(t *testing.T, store KeyStore, mk config.Secret, log *slog.Logger) *EncryptedSigner {
	t.Helper()
	s, err := NewEncryptedSigner(store, mk, log)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEncryptedSignerRoundTrip(t *testing.T) {
	store, mk := NewMemoryKeyStore(), masterKey(7)
	addr := newWallet(t, store, mk, agentA)
	s := newSigner(t, store, mk, nil)

	got, err := s.Address(t.Context(), agentA)
	if err != nil || got != addr {
		t.Fatalf("Address = %s, %v; want %s", got.Hex(), err, addr.Hex())
	}
	req := request(t, addr)
	sig, err := s.SignAuthorization(t.Context(), agentA, req)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := evm.TypedDataHash(req.Domain, req.Authorization)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := evm.RecoverSigner(digest, sig)
	if err != nil || signer != addr {
		t.Fatalf("recovered %s, %v; want %s", signer.Hex(), err, addr.Hex())
	}
	// Signing is deterministic (RFC 6979): re-signing the same stored authorization yields the same bytes (D-19).
	again, err := s.SignAuthorization(t.Context(), agentA, req)
	if err != nil || !bytes.Equal(sig, again) {
		t.Fatalf("re-sign differs: %x vs %x (%v)", sig, again, err)
	}
}

func TestEncryptionUsesFreshNonce(t *testing.T) {
	mk := masterKey(7)
	aead, err := newAEAD(mk)
	if err != nil {
		t.Fatal(err)
	}
	plain := bytes.Repeat([]byte{9}, 32)
	a, errA := seal(aead, agentA, plain)
	b, errB := seal(aead, agentA, plain)
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	if bytes.Equal(a[:gcmNonceSize], b[:gcmNonceSize]) || bytes.Equal(a, b) {
		t.Fatal("two encryptions share a nonce")
	}
	if bytes.Contains(a, plain) {
		t.Fatal("sealed key contains the plaintext")
	}
}

func TestWrongMasterKeyFails(t *testing.T) {
	store := NewMemoryKeyStore()
	addr := newWallet(t, store, masterKey(7), agentA)
	req := request(t, addr)

	if _, err := newSigner(t, store, masterKey(8), nil).SignAuthorization(t.Context(), agentA, req); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong master key: err = %v, want ErrDecrypt", err)
	}

	// The agent ID is the AAD: a sealed key copied to another agent does not open.
	ek, err := store.Get(t.Context(), agentA)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(t.Context(), "agent-b", ek); err != nil {
		t.Fatal(err)
	}
	s := newSigner(t, store, masterKey(7), nil)
	if _, err := s.SignAuthorization(t.Context(), "agent-b", req); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("key moved to another agent: err = %v, want ErrDecrypt", err)
	}

	// A flipped ciphertext bit fails authentication.
	tampered := NewMemoryKeyStore()
	ek.Sealed[len(ek.Sealed)-1] ^= 1
	if err := tampered.Put(t.Context(), agentA, ek); err != nil {
		t.Fatal(err)
	}
	if _, err := newSigner(t, tampered, masterKey(7), nil).SignAuthorization(t.Context(), agentA, req); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("tampered key: err = %v, want ErrDecrypt", err)
	}

	for _, n := range []int{0, 16, 31, 33} {
		if _, err := NewEncryptedSigner(store, config.NewSecret(make([]byte, n)), nil); !errors.Is(err, ErrBadMasterKey) {
			t.Errorf("master key of %d bytes: err = %v, want ErrBadMasterKey", n, err)
		}
	}
}

func TestSignerRefusesWrongPayer(t *testing.T) {
	store, mk := NewMemoryKeyStore(), masterKey(7)
	newWallet(t, store, mk, agentA)
	other := newWallet(t, store, mk, "agent-b")
	s := newSigner(t, store, mk, nil)
	if _, err := s.SignAuthorization(t.Context(), agentA, request(t, other)); !errors.Is(err, ErrWrongPayer) {
		t.Fatalf("err = %v, want ErrWrongPayer", err)
	}
	if _, err := s.SignAuthorization(t.Context(), "missing", request(t, other)); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("err = %v, want ErrKeyNotFound", err)
	}
}

func TestMemoryKeyStoreRefusesOverwrite(t *testing.T) {
	store, mk := NewMemoryKeyStore(), masterKey(7)
	newWallet(t, store, mk, agentA)
	_, ek, err := GenerateKey(mk, agentA)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(t.Context(), agentA, ek); !errors.Is(err, ErrKeyExists) {
		t.Fatalf("err = %v, want ErrKeyExists", err)
	}
}

func TestSignerNeverLogsKey(t *testing.T) {
	store, mk := NewMemoryKeyStore(), masterKey(7)
	addr := newWallet(t, store, mk, agentA)
	ek, err := store.Get(t.Context(), agentA)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := newAEAD(mk)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := open(aead, agentA, ek)
	if err != nil {
		t.Fatal(err)
	}
	raw := crypto.FromECDSA(pk.k)

	var logs bytes.Buffer
	text := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	jsonLog := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := newSigner(t, store, mk, text)
	if _, err := s.SignAuthorization(t.Context(), agentA, request(t, addr)); err != nil {
		t.Fatal(err)
	}
	_, failErr := newSigner(t, store, masterKey(8), jsonLog).SignAuthorization(t.Context(), agentA, request(t, addr))
	for _, l := range []*slog.Logger{text, jsonLog} {
		l.Info("dump", "key", pk, "encrypted", ek, "signer", s, "master", mk, "err", failErr)
	}
	formatted := fmt.Sprintf("%v %+v %#v %s %x %X %q|%v %+v %#v %s %x %q|%v %+v %#v %s %x %q|%v",
		pk, pk, pk, pk, pk, pk, pk, ek, ek, ek, ek, ek, ek, s, s, s, s, s, s, failErr)
	formatted += fmt.Sprint(&pk, []privateKey{pk}, map[string]EncryptedKey{agentA: ek}, *s)

	out := logs.String() + formatted
	if !strings.Contains(out, addr.Hex()) || !strings.Contains(out, "[redacted]") {
		t.Fatalf("capture looks empty, test would pass vacuously: %q", out)
	}
	masterRaw := mk.Reveal()
	forbidden := map[string]string{
		"key hex":       hex.EncodeToString(raw),
		"key HEX":       strings.ToUpper(hex.EncodeToString(raw)),
		"key base64":    base64.StdEncoding.EncodeToString(raw),
		"key bytes":     string(raw),
		"key decimal":   new(big.Int).SetBytes(raw).String(),
		"sealed hex":    hex.EncodeToString(ek.Sealed),
		"sealed base64": base64.StdEncoding.EncodeToString(ek.Sealed),
		"master hex":    hex.EncodeToString(masterRaw),
		"master base64": base64.StdEncoding.EncodeToString(masterRaw),
	}
	for name, s := range forbidden {
		if strings.Contains(out, s) {
			t.Errorf("output leaks the %s", name)
		}
	}
}
