package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

const (
	agentKey   = "apk_test_KEEPMEOUTOFLOGS2345678901234567890ABCDEFGHIJ"
	pausedKey  = "apk_test_PAUSEDAGENTKEY234567890123456789ABCDEFGHIJKL"
	adminToken = "admin-token-KEEPMEOUTOFLOGS-0123456789"
)

// fakeKeys is an in-memory AgentKeyLookup keyed by sha256(key).
type fakeKeys struct {
	agents map[[32]byte]httpapi.AgentPrincipal
	err    error // returned for every lookup when set
	calls  int
}

func newFakeKeys() *fakeKeys {
	return &fakeKeys{agents: map[[32]byte]httpapi.AgentPrincipal{
		sha256.Sum256([]byte(agentKey)):  {AgentID: "agent-1", Name: "researcher", Status: httpapi.AgentActive},
		sha256.Sum256([]byte(pausedKey)): {AgentID: "agent-2", Name: "sleepy", Status: httpapi.AgentPaused},
	}}
}

func (f *fakeKeys) LookupByKeyHash(_ context.Context, h [32]byte) (httpapi.AgentPrincipal, error) {
	f.calls++
	if f.err != nil {
		return httpapi.AgentPrincipal{}, f.err
	}
	p, ok := f.agents[h]
	if !ok {
		return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
	}
	return p, nil
}

// authRouter mounts GET /v1/whoami behind AgentAuth and GET /v1/admin/ping behind AdminAuth.
func authRouter(t *testing.T, keys *fakeKeys, admin string) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	r := routerWith(t, httpapi.Deps{
		Ready: httpapi.NewReadiness(),
		Auth:  httpapi.NewAuthenticator(keys, config.NewSecret([]byte(admin))),
	}, &logs)
	r.Agent.GET("/whoami", func(c *gin.Context) {
		p, ok := httpapi.PrincipalFrom(c)
		if !ok {
			httpapi.Abort(c, errors.New("no principal"))
			return
		}
		c.JSON(http.StatusOK, gin.H{"agent_id": p.AgentID, "status": p.Status})
	})
	r.Admin.GET("/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	return r, &logs
}

func bearer(v string) map[string]string { return map[string]string{"Authorization": v} }

func wantProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code httpapi.Code) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d (%s)", rec.Code, status, rec.Body)
	}
	if p := decodeProblem(t, rec); p["code"] != string(code) {
		t.Fatalf("code %v, want %s", p["code"], code)
	}
	if got := rec.Header().Get("WWW-Authenticate"); (status == http.StatusUnauthorized) != (got == "Bearer") {
		t.Fatalf("status %d with WWW-Authenticate %q", status, got)
	}
}

func TestAgentAuthRejects(t *testing.T) {
	cases := map[string]map[string]string{
		"missing":       nil,
		"empty":         bearer(""),
		"basic scheme":  bearer("Basic " + agentKey),
		"no token":      bearer("Bearer"),
		"blank token":   bearer("Bearer "),
		"two tokens":    bearer("Bearer " + agentKey + " extra"),
		"too long":      bearer("Bearer " + strings.Repeat("a", 513)),
		"unknown key":   bearer("Bearer apk_test_NOTAKEY"),
		"key as scheme": bearer(agentKey),
		"leading space": bearer(" Bearer " + agentKey),
	}
	for name, hdr := range cases {
		t.Run(name, func(t *testing.T) {
			r, _ := authRouter(t, newFakeKeys(), adminToken)
			wantProblem(t, get(r, "/v1/whoami", hdr), http.StatusUnauthorized, httpapi.CodeUnauthenticated)
		})
	}
}

func TestAgentAuthAccepts(t *testing.T) {
	r, logs := authRouter(t, newFakeKeys(), adminToken)
	for _, hdr := range []string{"Bearer " + agentKey, "bearer " + agentKey} {
		rec := get(r, "/v1/whoami", bearer(hdr))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"agent_id":"agent-1"`) {
			t.Fatalf("%q: got %d %s", hdr, rec.Code, rec.Body)
		}
	}
	if !strings.Contains(logs.String(), `"agent_id":"agent-1"`) {
		t.Fatalf("request log lacks agent_id: %s", logs)
	}
}

// TestPausedAgentAuthenticates: a paused agent can still read; purchases are denied by
// policy (agent_paused), not by authentication (api-design.md §1.2, D-22).
func TestPausedAgentAuthenticates(t *testing.T) {
	r, _ := authRouter(t, newFakeKeys(), adminToken)
	rec := get(r, "/v1/whoami", bearer("Bearer "+pausedKey))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"paused"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
}

func TestAgentAuthAdminTokenForbidden(t *testing.T) {
	keys := newFakeKeys()
	r, _ := authRouter(t, keys, adminToken)
	wantProblem(t, get(r, "/v1/whoami", bearer("Bearer "+adminToken)), http.StatusForbidden, httpapi.CodeForbidden)
	if keys.calls != 0 {
		t.Fatalf("admin token was looked up as an agent key (%d calls)", keys.calls)
	}
}

func TestAgentAuthLookupFailureIs500(t *testing.T) {
	keys := newFakeKeys()
	keys.err = errors.New("dial tcp 10.0.0.5:5432: connection refused")
	r, logs := authRouter(t, keys, adminToken)
	rec := get(r, "/v1/whoami", bearer("Bearer "+agentKey))
	wantProblem(t, rec, http.StatusInternalServerError, httpapi.CodeInternal)
	if strings.Contains(rec.Body.String(), "10.0.0.5") {
		t.Fatalf("body leaks the store error: %s", rec.Body)
	}
	if !strings.Contains(logs.String(), "connection refused") {
		t.Fatalf("store error not logged: %s", logs)
	}
}

func TestAdminAuth(t *testing.T) {
	cases := []struct {
		name   string
		admin  string // configured token
		hdr    map[string]string
		status int
		code   httpapi.Code
	}{
		{"admin token", adminToken, bearer("Bearer " + adminToken), 200, ""},
		{"missing", adminToken, nil, 401, httpapi.CodeUnauthenticated},
		{"wrong token", adminToken, bearer("Bearer nope"), 401, httpapi.CodeUnauthenticated},
		{"prefix of token", adminToken, bearer("Bearer " + adminToken[:len(adminToken)-1]), 401, httpapi.CodeUnauthenticated},
		{"token plus suffix", adminToken, bearer("Bearer " + adminToken + "x"), 401, httpapi.CodeUnauthenticated},
		{"case differs", adminToken, bearer("Bearer " + strings.ToUpper(adminToken)), 401, httpapi.CodeUnauthenticated},
		{"agent key", adminToken, bearer("Bearer " + agentKey), 401, httpapi.CodeUnauthenticated},
		{"admin disabled", "", bearer("Bearer " + adminToken), 401, httpapi.CodeUnauthenticated},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := authRouter(t, newFakeKeys(), tt.admin)
			rec := get(r, "/v1/admin/ping", tt.hdr)
			if tt.status == 200 {
				if rec.Code != 200 {
					t.Fatalf("got %d %s", rec.Code, rec.Body)
				}
				return
			}
			wantProblem(t, rec, tt.status, tt.code)
		})
	}
}

// TestAdminAuthNeverLooksUpAgentKeys: whatever the credential, the admin path makes no
// agent-key lookup, so it costs no DB query and a DB outage cannot make it 500.
func TestAdminAuthNeverLooksUpAgentKeys(t *testing.T) {
	keys := newFakeKeys()
	keys.err = errors.New("db down")
	r, _ := authRouter(t, keys, adminToken)
	for _, hdr := range []map[string]string{nil, bearer("Bearer nope"), bearer("Bearer " + agentKey)} {
		wantProblem(t, get(r, "/v1/admin/ping", hdr), http.StatusUnauthorized, httpapi.CodeUnauthenticated)
	}
	if rec := get(r, "/v1/admin/ping", bearer("Bearer "+adminToken)); rec.Code != http.StatusOK {
		t.Fatalf("admin token: %d", rec.Code)
	}
	if keys.calls != 0 {
		t.Fatalf("admin auth made %d agent-key lookups", keys.calls)
	}
}

// TestCredentialsNeverLogged sends every kind of credential, valid or not, and asserts
// none of them reaches the log output.
func TestCredentialsNeverLogged(t *testing.T) {
	keys := newFakeKeys()
	r, logs := authRouter(t, keys, adminToken)
	for _, path := range []string{"/v1/whoami", "/v1/admin/ping", "/livez", "/nope"} {
		for _, tok := range []string{agentKey, adminToken, "apk_test_UNKNOWNKEEPMEOUTOFLOGS"} {
			get(r, path, bearer("Bearer "+tok))
		}
	}
	keys.err = errors.New("db down")
	get(r, "/v1/whoami", bearer("Bearer "+agentKey))
	if logs.Len() == 0 {
		t.Fatal("no logs captured")
	}
	for _, secret := range []string{agentKey, adminToken, "KEEPMEOUTOFLOGS", "Bearer"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("%q in logs:\n%s", secret, logs)
		}
	}
}

func TestBearerToken(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"Bearer abc", "abc", true},
		{"BEARER abc", "abc", true},
		{"Bearer  abc", "", false},
		{"Bearer abc\t", "", false},
		{"Bearer é", "", false},
		{"Token abc", "", false},
		{"", "", false},
		{"Bearer " + strings.Repeat("a", 512), strings.Repeat("a", 512), true},
		{"Bearer " + strings.Repeat("a", 513), "", false},
		{"Bearer ", "", false},
		{"Bearer", "", false},
		{" Bearer x", "", false},
		{"Bearer x ", "", false},
	}
	for _, tt := range tests {
		got, ok := httpapi.BearerToken(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("BearerToken(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestNewAuthenticatorPanicsOnNilLookup(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("want panic")
		}
	}()
	httpapi.NewAuthenticator(nil, config.NewSecret([]byte("x")))
}

func TestAdminRoutesRequireToken(t *testing.T) {
	router, _ := authRouter(t, newFakeKeys(), adminToken)
	const localOrigin = "http://localhost:3000"
	preflight := func(path, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodOptions, path, nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", http.MethodGet)
		req.Header.Set("Access-Control-Request-Headers", "authorization")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	allowed := preflight("/v1/admin/ping", localOrigin)
	if allowed.Code != http.StatusNoContent || allowed.Header().Get("Access-Control-Allow-Origin") != localOrigin ||
		!strings.Contains(allowed.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("local preflight = %d %v", allowed.Code, allowed.Header())
	}
	for _, rejected := range []*httptest.ResponseRecorder{
		preflight("/v1/admin/ping", "http://elsewhere.test:3000"),
		preflight("/v1/whoami", localOrigin),
	} {
		if rejected.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("unexpected CORS permissions: %v", rejected.Header())
		}
	}
	denied := get(router, "/v1/admin/ping", map[string]string{"Origin": localOrigin})
	if denied.Code != http.StatusUnauthorized || denied.Header().Get("Access-Control-Allow-Origin") != localOrigin {
		t.Fatalf("request without token = %d %v", denied.Code, denied.Header())
	}
	authorized := get(router, "/v1/admin/ping", map[string]string{
		"Origin": localOrigin, "Authorization": "Bearer " + adminToken,
	})
	if authorized.Code != http.StatusOK || authorized.Header().Get("Access-Control-Allow-Origin") != localOrigin {
		t.Fatalf("authorized local request = %d %v", authorized.Code, authorized.Header())
	}
}
