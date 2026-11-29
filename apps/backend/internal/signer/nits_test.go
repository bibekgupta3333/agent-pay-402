package signer

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestEmptyAgentIDRefused(t *testing.T) {
	mk := masterKey(7)
	if _, _, err := GenerateKey(mk, ""); !errors.Is(err, ErrEmptyAgentID) {
		t.Fatalf("GenerateKey(\"\"): err = %v, want ErrEmptyAgentID", err)
	}
	_, ek, err := GenerateKey(mk, agentA)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewMemoryKeyStore().Put(t.Context(), "", ek); !errors.Is(err, ErrEmptyAgentID) {
		t.Fatalf("Put(\"\"): err = %v, want ErrEmptyAgentID", err)
	}
}

func TestRefusalLogCapsSellerStrings(t *testing.T) {
	store, mk := NewMemoryKeyStore(), masterKey(7)
	addr := newWallet(t, store, mk, agentA)
	var logs bytes.Buffer
	s := newSigner(t, store, mk, slog.New(slog.NewTextHandler(&logs, nil)))

	huge := strings.Repeat("Z", 100_000)
	for name, mutate := range map[string]func(*Request){
		"network": func(r *Request) { r.Network = huge },
		"name":    func(r *Request) { r.Domain.Name = huge },
		"version": func(r *Request) { r.Domain.Version = huge },
	} {
		logs.Reset()
		req := request(t, addr)
		mutate(&req)
		_, err := s.SignAuthorization(t.Context(), agentA, req)
		if !errors.Is(err, ErrNotAllowlisted) {
			t.Fatalf("%s: err = %v, want ErrNotAllowlisted", name, err)
		}
		if !strings.Contains(logs.String(), "signing refused") {
			t.Fatalf("%s: no refusal logged", name)
		}
		if len(err.Error()) > 200 || logs.Len() > 500 {
			t.Fatalf("%s: seller string not capped (err %d bytes, log %d bytes)", name, len(err.Error()), logs.Len())
		}
	}
}
