//go:build integration

package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

// TestCreateAgentShowsKeyOnce: POST /v1/admin/agents returns the key once; Postgres holds only
// its SHA-256; no later read (GET, list) and no log line shows it; the hash authenticates it.
func TestCreateAgentShowsKeyOnce(t *testing.T) {
	var logs bytes.Buffer
	svc, pool, _ := newTestService(t, &logs)
	h := router(t, svc, &logs)

	rec := do(h, http.MethodPost, "/v1/admin/agents", `{"name":"research-agent"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var created CreatedJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	key := created.APIKey
	if !strings.HasPrefix(key, KeyPrefix) || created.WalletAddress != created.Agent.WalletAddress {
		t.Fatalf("create body: %s", rec.Body)
	}
	secret := strings.TrimPrefix(key, KeyPrefix)[displayChars:] // past the stored display prefix

	// Shown once: neither the detail nor the list returns it again.
	for _, path := range []string{"/v1/admin/agents/" + created.Agent.ID, "/v1/admin/agents"} {
		rec := do(h, http.MethodGet, path, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), created.Agent.ID) {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "api_key") {
			t.Fatalf("GET %s shows the key again: %s", path, rec.Body)
		}
	}

	// Stored as SHA-256 only: no column of any agent table holds the key.
	var dump string
	if err := pool.QueryRow(t.Context(), `
SELECT concat_ws('|', (SELECT string_agg(t::text, '|') FROM agents t),
                      (SELECT string_agg(t::text, '|') FROM agent_api_keys t),
                      (SELECT string_agg(t::text, '|') FROM wallets t))`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dump, created.Agent.ID) || strings.Contains(dump, secret) {
		t.Fatalf("plaintext key in the database (or empty dump): %s", dump)
	}

	// The hash authenticates it.
	p, err := NewPostgresRepository(pool).LookupByKeyHash(t.Context(), sha256.Sum256([]byte(key)))
	if err != nil || p.AgentID != created.Agent.ID || p.Status != httpapi.AgentActive {
		t.Fatalf("lookup: %+v, %v", p, err)
	}

	if !strings.Contains(logs.String(), "agent created") || strings.Contains(logs.String(), secret) {
		t.Fatalf("logs leak the key or miss the create: %s", logs.String())
	}
}

// TestListAndPatchAgainstPostgres: cursor pages walk every agent newest first without
// overlap; filters work; PATCH bumps the version and honours If-Match.
func TestListAndPatchAgainstPostgres(t *testing.T) {
	svc, _, clk := newTestService(t, nil)
	ctx := t.Context()
	var made []Agent
	for _, name := range []string{"alpha", "beta", "gamma", "delta", "alpine"} {
		clk.Advance(time.Millisecond)
		c, err := svc.Create(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, c.Agent)
	}

	var seen []string
	q := ListQuery{Limit: 2}
	for {
		page, err := svc.List(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range page.Agents {
			seen = append(seen, a.Name)
		}
		if page.Next == nil {
			break
		}
		q.After = page.Next
	}
	if got := strings.Join(seen, ","); got != "alpine,delta,gamma,beta,alpha" {
		t.Fatalf("pages = %s", got)
	}

	page, err := svc.List(ctx, ListQuery{Limit: 10, NamePrefix: "alp"})
	if err != nil || len(page.Agents) != 2 || page.Next != nil {
		t.Fatalf("prefix filter: %+v, %v", page, err)
	}
	if page, err := svc.List(ctx, ListQuery{Limit: 10, NamePrefix: "%"}); err != nil || len(page.Agents) != 0 {
		t.Fatalf("a %% prefix is literal, not a wildcard: %+v, %v", page, err)
	}

	beta := made[1]
	one := 1
	clk.Advance(time.Second)
	a, err := svc.SetStatus(ctx, beta.ID, StatusPaused, &one)
	if err != nil || a.Status != StatusPaused || a.Version != 2 || !a.UpdatedAt.Equal(clk.Now()) || a.WalletAddress != beta.WalletAddress {
		t.Fatalf("pause: %+v, %v", a, err)
	}
	if _, err := svc.SetStatus(ctx, beta.ID, StatusActive, &one); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale If-Match: err = %v", err)
	}
	two := 2
	for _, m := range []*int{nil, &two} {
		same, err := svc.SetStatus(ctx, beta.ID, StatusPaused, m)
		if err != nil || same.Version != 2 || !same.UpdatedAt.Equal(a.UpdatedAt) {
			t.Fatalf("no-op PATCH (If-Match %v) must not bump the version: %+v, %v", m, same, err)
		}
	}
	if _, err := svc.SetStatus(ctx, beta.ID, StatusPaused, &one); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("no-op with a stale If-Match: err = %v, want ErrVersionConflict", err)
	}
	if _, err := svc.SetStatus(ctx, "0193a0a0-0000-7000-8000-000000000999", StatusActive, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown agent: err = %v", err)
	}
	page, err = svc.List(ctx, ListQuery{Limit: 10, Status: StatusPaused})
	if err != nil || len(page.Agents) != 1 || page.Agents[0].ID != beta.ID {
		t.Fatalf("status filter: %+v, %v", page, err)
	}
}
