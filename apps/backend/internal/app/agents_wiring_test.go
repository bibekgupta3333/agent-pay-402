package app

import (
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

const wiredAgentID = "0193a0a0-0000-7000-8000-000000000001"

// fakeAgents serves one agent; everything else is not found.
type fakeAgents struct{}

func (fakeAgents) Create(context.Context, string) (agent.Created, error) {
	return agent.Created{}, agent.ErrNameTaken
}

func (fakeAgents) List(context.Context, agent.ListQuery) (agent.Page, error) {
	return agent.Page{}, nil
}

func (fakeAgents) GetDetail(_ context.Context, id string) (agent.Detail, error) {
	if id != wiredAgentID {
		return agent.Detail{}, agent.ErrNotFound
	}
	return agent.Detail{Agent: agent.Agent{ID: id, Name: "wired", Status: agent.StatusActive, Version: 1}}, nil
}

func (fakeAgents) SetStatus(context.Context, string, agent.Status, *int) (agent.Agent, error) {
	return agent.Agent{}, agent.ErrNotFound
}

// oneKey knows exactly one agent key, by hash.
type oneKey struct{ hash [32]byte }

func (k oneKey) LookupByKeyHash(_ context.Context, h [32]byte) (httpapi.AgentPrincipal, error) {
	if h != k.hash {
		return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
	}
	return httpapi.AgentPrincipal{AgentID: wiredAgentID, Name: "wired", Status: httpapi.AgentActive}, nil
}

// TestAPIServesAgents: the api server mounts the admin agent routes and authenticates agent
// keys through Deps.AgentKeys; the gateway serves neither.
func TestAPIServesAgents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a, err := New(Deps{
		Config:    config.Config{AdminToken: config.NewSecret([]byte("admin-secret"))},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock:     clock.NewFake(time.Unix(1_700_000_000, 0)),
		NewTicker: func(time.Duration) Ticker { return nil },
		After:     time.After,
		AgentKeys: oneKey{hash: sha256.Sum256([]byte("apk_test_wired"))},
		Agents:    fakeAgents{},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, ok := a.apiServer().handler.(*httpapi.Router)
	if !ok {
		t.Fatal("api handler is not a *httpapi.Router")
	}
	rec := call(rt, "/v1/admin/agents/"+wiredAgentID, "Bearer admin-secret")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"wired"`) {
		t.Fatalf("/v1/admin/agents/{id}: %d %s", rec.Code, rec.Body)
	}
	if rec := call(rt, "/v1/admin/agents/"+wiredAgentID, "Bearer apk_test_wired"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("agent key on an admin route: %d", rec.Code)
	}

	rt.Agent.GET("/whoami", func(c *gin.Context) {
		p, _ := httpapi.PrincipalFrom(c)
		c.String(http.StatusOK, p.AgentID)
	})
	if rec := call(rt, "/v1/whoami", "Bearer apk_test_wired"); rec.Code != http.StatusOK || rec.Body.String() != wiredAgentID {
		t.Fatalf("agent key: %d %s", rec.Code, rec.Body)
	}
	if rec := call(rt, "/v1/whoami", "Bearer apk_test_other"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown key: %d", rec.Code)
	}
	if rec := call(a.gatewayServer().handler, "/v1/admin/agents/"+wiredAgentID, "Bearer admin-secret"); rec.Code != http.StatusNotFound {
		t.Fatalf("gateway must not serve agents: %d", rec.Code)
	}
}
