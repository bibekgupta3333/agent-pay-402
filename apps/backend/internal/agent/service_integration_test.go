//go:build integration

package agent

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/signer"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

var testMasterKey = config.NewSecret(bytes.Repeat([]byte{7}, config.MasterKeySize))

// newTestService returns a Service on a fresh migrated database, logging into logs.
func newTestService(t *testing.T, logs *bytes.Buffer) (*Service, *pgxpool.Pool, *clock.Fake) {
	t.Helper()
	pool := storetest.MigratedDB(t)
	clk := clock.NewFake(time.Date(2026, 11, 29, 14, 2, 11, 482_000_000, time.UTC))
	var log *slog.Logger
	if logs != nil {
		log = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	svc, err := NewService(ServiceDeps{
		Tx: store.New(pool), Repo: NewPostgresRepository(pool), MasterKey: testMasterKey,
		Clock: clk, Rand: rand.Reader, Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, pool, clk
}

// TestServiceCreate: one call writes the agent, the key hash and an encrypted wallet whose key
// signs for the returned address; only the hash of the key is stored.
func TestServiceCreate(t *testing.T) {
	var logs bytes.Buffer
	svc, pool, clk := newTestService(t, &logs)
	ctx := t.Context()

	c, err := svc.Create(ctx, "research-agent")
	if err != nil {
		t.Fatal(err)
	}
	a := c.Agent
	if a.Name != "research-agent" || a.Status != StatusActive || a.Version != 1 || !a.CreatedAt.Equal(clk.Now()) {
		t.Fatalf("created agent = %+v", a)
	}
	if !strings.HasPrefix(c.APIKey.Reveal(), KeyPrefix) || !strings.HasPrefix(a.WalletAddress, "0x") {
		t.Fatalf("key/address shape: %s", a.WalletAddress)
	}
	if got, err := svc.Get(ctx, a.ID); err != nil || got != a {
		t.Fatalf("Get = %+v, %v; want %+v", got, err, a)
	}

	var hash []byte
	var prefix string
	if err := pool.QueryRow(ctx, `SELECT key_hash, prefix FROM agent_api_keys WHERE agent_id = $1`, a.ID).
		Scan(&hash, &prefix); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte(c.APIKey.Reveal()))
	if !bytes.Equal(hash, want[:]) || prefix != c.APIKey.DisplayPrefix() {
		t.Fatalf("stored hash/prefix do not match the key (prefix %q)", prefix)
	}

	// The stored wallet signs for the address the API shows.
	sg, err := signer.NewEncryptedSigner(signer.NewPostgresKeyStore(pool), testMasterKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := sg.Address(ctx, a.ID)
	if err != nil || strings.ToLower(addr.Hex()) != a.WalletAddress {
		t.Fatalf("signer address %s, %v; agent shows %s", addr.Hex(), err, a.WalletAddress)
	}
	now := clk.Now()
	auth, err := evm.BuildAuthorization(addr, common.HexToAddress("0x209693Bc6afc0C5328bA36FaF03C514EF312287C"), 1, now, now.Add(time.Minute), [32]byte{9})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sg.SignAuthorization(ctx, a.ID, signer.Request{
		Network: evm.BaseSepoliaNetwork, Asset: common.HexToAddress(evm.BaseSepoliaUSDC), Domain: evm.BaseSepoliaUSDCDomain(),
		Authorization: auth,
	}); err != nil {
		t.Fatalf("sign with the created wallet: %v", err)
	}

	// The log names the agent and the key prefix, never the key.
	secret := strings.TrimPrefix(c.APIKey.Reveal(), KeyPrefix)
	if !strings.Contains(logs.String(), a.ID) || strings.Contains(logs.String(), secret[displayChars:]) {
		t.Fatalf("log: %s", logs.String())
	}
}

func TestServiceCreateRefusals(t *testing.T) {
	svc, pool, _ := newTestService(t, nil)
	ctx := t.Context()
	if _, err := svc.Create(ctx, "dup"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dup", "DUP", "Dup"} {
		if _, err := svc.Create(ctx, name); !errors.Is(err, ErrNameTaken) {
			t.Fatalf("duplicate name %q: err = %v, want ErrNameTaken (names are unique ignoring case)", name, err)
		}
	}
	if _, err := svc.Create(ctx, " bad"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("bad name: err = %v, want ErrInvalidName", err)
	}
	// The failed create left nothing behind: one agent, one key, one wallet.
	for _, table := range []string{"agents", "agent_api_keys", "wallets"} {
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s has %d rows (%v), want 1", table, n, err)
		}
	}
	if _, err := svc.Get(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get malformed id: err = %v", err)
	}
	if _, err := svc.Get(ctx, "0193a0a0-0000-7000-8000-000000000999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get unknown id: err = %v", err)
	}
}
