package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

const (
	adminToken = "admin-secret"
	testID     = "0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01"
)

// fakeAdmin records calls and returns canned results.
type fakeAdmin struct {
	created   Created
	agent     Agent
	page      Page
	err       error
	gotName   string
	gotQuery  ListQuery
	gotID     string
	gotStatus Status
	gotMatch  *int
}

func (f *fakeAdmin) Create(_ context.Context, name string) (Created, error) {
	f.gotName = name
	return f.created, f.err
}

func (f *fakeAdmin) List(_ context.Context, q ListQuery) (Page, error) {
	f.gotQuery = q
	return f.page, f.err
}

func (f *fakeAdmin) GetDetail(_ context.Context, id string) (Detail, error) {
	f.gotID = id
	return Detail{Agent: f.agent}, f.err
}

func (f *fakeAdmin) SetStatus(_ context.Context, id string, s Status, ifMatch *int) (Agent, error) {
	f.gotID, f.gotStatus, f.gotMatch = id, s, ifMatch
	return f.agent, f.err
}

type rejectKeys struct{}

func (rejectKeys) LookupByKeyHash(context.Context, [32]byte) (httpapi.AgentPrincipal, error) {
	return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
}

func sampleAgent() Agent {
	t := time.Date(2026, 11, 28, 14, 2, 11, 482_123_000, time.UTC)
	return Agent{ID: testID, Name: "research-agent", Status: StatusActive, Version: 1,
		WalletAddress: "0x9a1b3c00000000000000000000000000000077e0", CreatedAt: t, UpdatedAt: t}
}

// router mounts the handler on a real httpapi router (auth, problems, request log into logs).
func router(t *testing.T, svc Admin, logs *bytes.Buffer) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rt := httpapi.NewRouter(httpapi.Deps{
		Log: log, Clock: clock.NewFake(time.Unix(1_700_000_000, 0)), Ready: httpapi.NewReadiness(),
		Auth: httpapi.NewAuthenticator(rejectKeys{}, config.NewSecret([]byte(adminToken))),
	})
	NewHandler(svc).Register(rt.Admin)
	return rt
}

func do(h http.Handler, method, path, body string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func problemCode(t *testing.T, rec *httptest.ResponseRecorder) (httpapi.Code, []httpapi.FieldError) {
	t.Helper()
	var p httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("not a problem body: %s", rec.Body)
	}
	return p.Code, p.Errors
}

// TestCreateHandlerShowsKeyOnceNotInLogs: the 201 body carries the key, is not cacheable,
// and no log line of the request contains it.
func TestCreateHandlerShowsKeyOnceNotInLogs(t *testing.T) {
	key := NewAPIKey(sha256.Sum256([]byte("handler test")))
	svc := &fakeAdmin{created: Created{Agent: sampleAgent(), APIKey: key}}
	var logs bytes.Buffer
	h := router(t, svc, &logs)

	rec := do(h, http.MethodPost, "/v1/admin/agents", `{"name":"research-agent"}`)
	if rec.Code != http.StatusCreated || svc.gotName != "research-agent" {
		t.Fatalf("status %d, name %q: %s", rec.Code, svc.gotName, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("create response must be Cache-Control: no-store")
	}
	var got CreatedJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := CreatedJSON{
		Agent: AgentJSON{ID: testID, Name: "research-agent", Status: StatusActive, Version: 1,
			WalletAddress: sampleAgent().WalletAddress,
			CreatedAt:     "2026-11-28T14:02:11.482Z", UpdatedAt: "2026-11-28T14:02:11.482Z"},
		WalletAddress: sampleAgent().WalletAddress,
		APIKey:        key.Reveal(),
	}
	if got != want {
		t.Fatalf("body:\n got %+v\nwant %+v", got, want)
	}
	if !strings.Contains(logs.String(), `"status":201`) {
		t.Fatalf("request was not logged, test would pass vacuously: %s", logs.String())
	}
	if strings.Contains(logs.String(), strings.TrimPrefix(key.Reveal(), KeyPrefix)[displayChars:]) {
		t.Fatalf("the API key is in the logs: %s", logs.String())
	}
}

func TestCreateHandlerRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		svcErr error
		status int
		code   httpapi.Code
		field  string
	}{
		"missing name":   {`{}`, nil, 400, httpapi.CodeInvalidRequest, "name"},
		"unknown field":  {`{"name":"a","admin":true}`, nil, 400, httpapi.CodeInvalidRequest, ""},
		"not json":       {`name=a`, nil, 400, httpapi.CodeInvalidRequest, ""},
		"two objects":    {`{"name":"a"} {"name":"b"}`, nil, 400, httpapi.CodeInvalidRequest, ""},
		"trailing brace": {`{"name":"a"}}`, nil, 400, httpapi.CodeInvalidRequest, ""},
		"trailing junk":  {`{"name":"a"} x`, nil, 400, httpapi.CodeInvalidRequest, ""},
		"number name":    {`{"name":7}`, nil, 400, httpapi.CodeInvalidRequest, ""},
		"too large":      {`{"name":"` + strings.Repeat("a", MaxBodyBytes) + `"}`, nil, 413, httpapi.CodePayloadTooLarge, ""},
		"invalid name":   {`{"name":" a"}`, ErrInvalidName, 400, httpapi.CodeInvalidRequest, "name"},
		"name taken":     {`{"name":"a"}`, ErrNameTaken, 400, httpapi.CodeInvalidRequest, "name"},
		"db down":        {`{"name":"a"}`, errors.New("pg: secret detail"), 500, httpapi.CodeInternal, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			rec := do(router(t, &fakeAdmin{err: tc.svcErr}, &logs), http.MethodPost, "/v1/admin/agents", tc.body)
			code, fields := problemCode(t, rec)
			if rec.Code != tc.status || code != tc.code {
				t.Fatalf("got %d %s, want %d %s: %s", rec.Code, code, tc.status, tc.code, rec.Body)
			}
			if tc.field != "" && (len(fields) != 1 || fields[0].Field != tc.field) {
				t.Fatalf("errors = %+v, want field %s", fields, tc.field)
			}
			if strings.Contains(rec.Body.String(), "secret detail") || strings.Contains(rec.Body.String(), "api_key") {
				t.Fatalf("leak in body: %s", rec.Body)
			}
		})
	}
}

func TestGetHandler(t *testing.T) {
	var logs bytes.Buffer
	svc := &fakeAdmin{agent: sampleAgent()}
	rec := do(router(t, svc, &logs), http.MethodGet, "/v1/admin/agents/"+testID, "")
	if rec.Code != http.StatusOK || svc.gotID != testID {
		t.Fatalf("status %d id %q", rec.Code, svc.gotID)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// Exactly the public fields: never a key, a hash or the sealed wallet key.
	for _, k := range []string{"id", "name", "status", "version", "wallet_address", "created_at", "updated_at", "budget", "policy", "recent_payments"} {
		if _, ok := got[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	if len(got) != 10 {
		t.Fatalf("unexpected fields: %v", got)
	}

	rec = do(router(t, &fakeAdmin{err: ErrNotFound}, &logs), http.MethodGet, "/v1/admin/agents/nope", "")
	if code, _ := problemCode(t, rec); rec.Code != 404 || code != httpapi.CodeNotFound {
		t.Fatalf("unknown agent: %d %s", rec.Code, code)
	}
	// Admin auth guards the routes.
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/agents/"+testID, nil)
	req.Header.Set("Authorization", "Bearer apk_test_agentkey")
	rec = httptest.NewRecorder()
	router(t, svc, &logs).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("agent key on admin route: %d", rec.Code)
	}
}

func TestListHandler(t *testing.T) {
	var logs bytes.Buffer
	next := Cursor{CreatedAt: sampleAgent().CreatedAt, ID: testID}
	svc := &fakeAdmin{page: Page{Agents: []Agent{sampleAgent()}, Next: &next}}
	h := router(t, svc, &logs)

	rec := do(h, http.MethodGet, "/v1/admin/agents?limit=1&status=paused&q=res", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if svc.gotQuery.Limit != 1 || svc.gotQuery.Status != StatusPaused || svc.gotQuery.NamePrefix != "res" || svc.gotQuery.After != nil {
		t.Fatalf("query = %+v", svc.gotQuery)
	}
	var got ListJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 1 || got.NextCursor == nil {
		t.Fatalf("body = %s", rec.Body)
	}

	// The cursor we issued comes back as the same position; the default limit applies.
	if rec := do(h, http.MethodGet, "/v1/admin/agents?cursor="+*got.NextCursor, ""); rec.Code != http.StatusOK {
		t.Fatalf("next page: %d %s", rec.Code, rec.Body)
	}
	if a := svc.gotQuery.After; a == nil || !a.CreatedAt.Equal(next.CreatedAt) || a.ID != testID || svc.gotQuery.Limit != DefaultLimit {
		t.Fatalf("next-page query = %+v", svc.gotQuery)
	}

	// Last page: next_cursor is null, data is [] not null.
	svc.page = Page{}
	rec = do(h, http.MethodGet, "/v1/admin/agents", "")
	if body := rec.Body.String(); !strings.Contains(body, `"data":[]`) || !strings.Contains(body, `"next_cursor":null`) {
		t.Fatalf("empty page body: %s", body)
	}

	for _, q := range []string{"limit=0", "limit=201", "limit=x", "status=deleted", "cursor=bm9wZQ", "q=" + strings.Repeat("a", 65), "q=%00", "q=%FF", "q=a%0Ab"} {
		rec := do(h, http.MethodGet, "/v1/admin/agents?"+q, "")
		code, fields := problemCode(t, rec)
		if rec.Code != 400 || code != httpapi.CodeInvalidRequest || len(fields) != 1 || fields[0].Field != strings.SplitN(q, "=", 2)[0] {
			t.Errorf("?%s: %d %s %+v", q, rec.Code, code, fields)
		}
	}
}

func TestPatchHandler(t *testing.T) {
	var logs bytes.Buffer
	paused := sampleAgent()
	paused.Status, paused.Version = StatusPaused, 2
	svc := &fakeAdmin{agent: paused}
	h := router(t, svc, &logs)

	rec := do(h, http.MethodPatch, "/v1/admin/agents/"+testID, `{"status":"paused"}`, "If-Match", `"1"`)
	if rec.Code != http.StatusOK || svc.gotStatus != StatusPaused || svc.gotMatch == nil || *svc.gotMatch != 1 {
		t.Fatalf("status %d, got %q match %v: %s", rec.Code, svc.gotStatus, svc.gotMatch, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"status":"paused"`) {
		t.Fatalf("body: %s", rec.Body)
	}
	if rec := do(h, http.MethodPatch, "/v1/admin/agents/"+testID, `{"status":"active"}`); rec.Code != 200 || svc.gotMatch != nil {
		t.Fatalf("no If-Match: %d, match %v", rec.Code, svc.gotMatch)
	}

	for name, tc := range map[string]struct {
		body, ifMatch string
		svcErr        error
		status        int
		code          httpapi.Code
	}{
		"missing status": {`{}`, "", nil, 400, httpapi.CodeInvalidRequest},
		"bad status":     {`{"status":"deleted"}`, "", nil, 400, httpapi.CodeInvalidRequest},
		"rename":         {`{"name":"x"}`, "", nil, 400, httpapi.CodeInvalidRequest},
		"bad if-match":   {`{"status":"paused"}`, "v1", nil, 400, httpapi.CodeInvalidRequest},
		"stale version":  {`{"status":"paused"}`, "1", ErrVersionConflict, 409, httpapi.CodeVersionConflict},
		"unknown agent":  {`{"status":"paused"}`, "", ErrNotFound, 404, httpapi.CodeNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			rec := do(router(t, &fakeAdmin{err: tc.svcErr}, &logs), http.MethodPatch, "/v1/admin/agents/"+testID,
				tc.body, "If-Match", tc.ifMatch)
			if code, _ := problemCode(t, rec); rec.Code != tc.status || code != tc.code {
				t.Fatalf("got %d %s, want %d %s", rec.Code, code, tc.status, tc.code)
			}
		})
	}
}

func TestCursorRoundTrip(t *testing.T) {
	c := Cursor{CreatedAt: time.Date(2026, 11, 28, 14, 2, 11, 482_123_000, time.UTC), ID: testID}
	got, err := DecodeCursor(EncodeCursor(c))
	if err != nil || !got.CreatedAt.Equal(c.CreatedAt) || got.ID != c.ID {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	for _, s := range []string{"", "!!", "bm9wZQ", EncodeCursor(Cursor{CreatedAt: c.CreatedAt, ID: "x"})} {
		if _, err := DecodeCursor(s); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("DecodeCursor(%q) err = %v", s, err)
		}
	}
}
