//go:build integration

package agent

import (
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

func TestLookupByKeyHash(t *testing.T) {
	svc, pool, _ := newTestService(t, nil)
	repo := NewPostgresRepository(pool)
	ctx := t.Context()
	c, err := svc.Create(ctx, "looker")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("happy", func(t *testing.T) {
		p, err := repo.LookupByKeyHash(ctx, c.APIKey.Hash())
		want := httpapi.AgentPrincipal{AgentID: c.Agent.ID, Name: "looker", Status: httpapi.AgentActive}
		if err != nil || p != want {
			t.Fatalf("LookupByKeyHash = %+v, %v; want %+v", p, err, want)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		for _, h := range [][32]byte{{}, sha256.Sum256([]byte("apk_test_nope")), sha256.Sum256([]byte(c.APIKey.DisplayPrefix()))} {
			if _, err := repo.LookupByKeyHash(ctx, h); !errors.Is(err, httpapi.ErrUnknownAgentKey) {
				t.Fatalf("err = %v, want ErrUnknownAgentKey", err)
			}
		}
	})
	t.Run("paused principal", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `UPDATE agents SET status = 'paused' WHERE id = $1`, c.Agent.ID); err != nil {
			t.Fatal(err)
		}
		p, err := repo.LookupByKeyHash(ctx, c.APIKey.Hash())
		if err != nil || p.Status != httpapi.AgentPaused || p.AgentID != c.Agent.ID {
			t.Fatalf("paused agent: %+v, %v; want it to authenticate as paused", p, err)
		}
	})
	t.Run("revoked", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `UPDATE agent_api_keys SET revoked_at = now() WHERE agent_id = $1`, c.Agent.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.LookupByKeyHash(ctx, c.APIKey.Hash()); !errors.Is(err, httpapi.ErrUnknownAgentKey) {
			t.Fatalf("revoked key: err = %v, want ErrUnknownAgentKey", err)
		}
	})
}
