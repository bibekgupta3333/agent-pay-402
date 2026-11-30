//go:build integration

package adminpayments

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ledger"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const (
	settledID = "0193a0c4-0000-7000-8000-000000000003"
	deniedID  = "0193a0c4-0000-7000-8000-000000000002"
	failedID  = "0193a0c4-0000-7000-8000-000000000001"
	missingID = "0193a0c4-0000-7000-8000-000000000099"
	serviceID = "0193a0b1-1111-7000-8000-000000000001"
	otherSvc  = "0193a0b1-1111-7000-8000-000000000002"
	path      = "/v1/admin/payments"
)

func TestPaymentsCursorPagination(t *testing.T) {
	db, router, first, other, at := setup(t)
	insertPayment(t, db, settledID, first, serviceID, "SETTLED", at)
	insertPayment(t, db, deniedID, first, otherSvc, "DENIED", at)
	insertPayment(t, db, failedID, other, serviceID, "FAILED", at.Add(-time.Second))
	firstPage := decode[page](t, getPayment(router, path+"?limit=1", true))
	if len(firstPage.Data) != 1 || firstPage.Data[0].ID != settledID || firstPage.NextCursor == nil {
		t.Fatalf("first page = %+v", firstPage)
	}
	const newer = "0193a0c4-0000-7000-8000-000000000004"
	insertPayment(t, db, newer, other, serviceID, "CREATED", at.Add(time.Second))
	next := decode[page](t, getPayment(router, path+"?limit=2&cursor="+url.QueryEscape(*firstPage.NextCursor), true))
	if len(next.Data) != 2 || next.Data[0].ID != deniedID || next.Data[1].ID != failedID || next.NextCursor != nil {
		t.Fatalf("next page = %+v", next)
	}

	values := url.Values{
		"agent_id": {first}, "service_id": {otherSvc}, "state": {"DENIED"},
		"from": {at.In(time.FixedZone("UTC-03", -3*60*60)).Format(time.RFC3339Nano)},
		"to":   {at.Add(time.Second).Format(time.RFC3339Nano)},
	}
	match := decode[page](t, getPayment(router, path+"?"+values.Encode(), true))
	if len(match.Data) != 1 || match.Data[0].ID != deniedID || match.Data[0].DenialReason == nil ||
		*match.Data[0].DenialReason != "per_tx_max" || match.NextCursor != nil {
		t.Fatalf("filtered page = %+v", match)
	}
	rec := getPayment(router, path+"?agent_id="+missingID, true)
	if rec.Code != 200 || rec.Body.String() != `{"data":[],"next_cursor":null}` {
		t.Fatalf("empty page = %d %s", rec.Code, rec.Body)
	}
	until := decode[page](t, getPayment(router, path+"?to="+url.QueryEscape(at.Format(time.RFC3339Nano)), true))
	if len(until.Data) != 1 || until.Data[0].ID != failedID {
		t.Fatalf("exclusive upper bound page = %+v", until)
	}
	for _, query := range []string{"state=PENDING", "agent_id=abc", "service_id=abc", "from=yesterday",
		"to=today", "from=2026-12-01T00:00:00Z&to=2026-11-30T00:00:00Z",
		"limit=201", "limit=-1", "limit=1&limit=2", "cursor=bogus", "state=%xy"} {
		requireProblem(t, getPayment(router, path+"?"+query, true), 400, httpapi.CodeInvalidRequest)
	}
	requireProblem(t, getPayment(router, path, false), 401, httpapi.CodeUnauthenticated)
}

func TestPaymentsStatsObserved(t *testing.T) {
	db, router, first, other, at := setup(t)
	ctx := t.Context()
	insertPayment(t, db, settledID, first, serviceID, "SETTLED", at)
	insertPayment(t, db, deniedID, first, serviceID, "DENIED", at)
	insertPayment(t, db, failedID, other, serviceID, "FAILED", at)

	repo := events.NewAuditRepository(store.New(db))
	outcome := func(paymentID, eventType string) events.Event {
		t.Helper()
		event := events.Event{Subject: "agentpay.events." + eventType, Payload: []byte("{}")}
		const query = `
INSERT INTO outbox_events (id, type, payment_id, payload, published_at)
VALUES (gen_random_uuid(), $1, $2, '{}', now()) RETURNING id::text`
		if err := db.QueryRow(ctx, query, eventType, paymentID).Scan(&event.ID); err != nil {
			t.Fatal(err)
		}
		return event
	}
	observe := func(event events.Event) {
		t.Helper()
		if err := repo.Process(ctx, events.StatsConsumer, event, events.RefreshPaymentStats); err != nil {
			t.Fatal(err)
		}
	}
	settled := outcome(settledID, "payment.settled")
	denied := outcome(deniedID, "payment.denied")
	observe(outcome(settledID, "payment.unknown"))
	observe(outcome(failedID, "payment.failed"))
	if err := repo.Process(ctx, events.AuditConsumer, denied, repo.RecordEvent); err != nil {
		t.Fatal(err)
	}

	agentPath := path + "?agent_id=" + first
	feed := agentPath + "&stats_observed=true"
	all := decode[page](t, getPayment(router, agentPath, true))
	if len(all.Data) != 2 || all.Data[0].ID != settledID || all.Data[1].ID != deniedID {
		t.Fatalf("unfiltered payment page = %+v", all)
	}
	if got := decode[page](t, getPayment(router, agentPath+"&stats_observed=false", true)); !reflect.DeepEqual(got, all) {
		t.Fatalf("explicit false page = %+v, want %+v", got, all)
	}
	if got := decode[page](t, getPayment(router, feed, true)); len(got.Data) != 0 || got.NextCursor != nil {
		t.Fatalf("payment page before stats observed the current outcomes = %+v", got)
	}

	observe(denied)
	if got := decode[page](t, getPayment(router, feed, true)); !reflect.DeepEqual(got.Data, all.Data[1:]) || got.NextCursor != nil {
		t.Fatalf("payment page after denial was observed = %+v", got)
	}
	observe(settled)
	firstPage := decode[page](t, getPayment(router, feed+"&limit=1", true))
	if !reflect.DeepEqual(firstPage.Data, all.Data[:1]) || firstPage.NextCursor == nil {
		t.Fatalf("first observed page = %+v", firstPage)
	}
	nextPage := decode[page](t, getPayment(router, feed+"&limit=1&cursor="+url.QueryEscape(*firstPage.NextCursor), true))
	if !reflect.DeepEqual(nextPage.Data, all.Data[1:]) || nextPage.NextCursor != nil {
		t.Fatalf("next observed page = %+v", nextPage)
	}

	for _, query := range []string{"stats_observed=", "stats_observed=yes", "stats_observed=true&stats_observed=false"} {
		requireProblem(t, getPayment(router, path+"?"+query, true), 400, httpapi.CodeInvalidRequest)
	}
}

func TestPaymentDetailHistoryAndLedger(t *testing.T) {
	db, router, first, _, at := setup(t)
	ctx := t.Context()
	insertPayment(t, db, settledID, first, serviceID, "SETTLED", at)
	insertPayment(t, db, deniedID, first, serviceID, "DENIED", at)
	if _, err := db.Exec(ctx, `
INSERT INTO payment_events (payment_id, from_state, to_state, event, note, created_at)
VALUES ($1, NULL, 'CREATED', 'create', NULL, $2),
       ($1, 'SUBMITTED', 'SETTLED', 'settle_ok', 'confirmed', $2)`, settledID, at); err != nil {
		t.Fatal(err)
	}
	journal := ledger.New(db)
	var entryIDs []int64
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, makeEntry := range []func() (ledger.Entry, error){
			func() (ledger.Entry, error) { return ledger.ReserveEntry(settledID, first, 42) },
			func() (ledger.Entry, error) { return ledger.SettleEntry(settledID, first, 42) },
		} {
			entry, err := makeEntry()
			if err != nil {
				return err
			}
			id, err := journal.Post(ctx, tx, entry)
			if err != nil {
				return err
			}
			entryIDs = append(entryIDs, id)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, suffix := range []string{"", "/events", "/ledger"} {
		requireProblem(t, getPayment(router, path+"/"+missingID+suffix, true), 404, httpapi.CodeNotFound)
		requireProblem(t, getPayment(router, path+"/bad"+suffix, true), 404, httpapi.CodeNotFound)
		requireProblem(t, getPayment(router, path+"/"+settledID+suffix, false), 401, httpapi.CodeUnauthenticated)
	}
	rec := getPayment(router, path+"/"+settledID, true)
	result := decode[detail](t, rec)
	if result.ID != settledID || result.AgentID != first || result.ServiceID != serviceID || result.State != "SETTLED" ||
		result.Amount != 42 || result.IdempotencyKey != settledID || result.Version != 7 ||
		result.Decision == nil || *result.Decision != "allow" || result.DenialReason != nil || result.FailureReason != nil ||
		!result.CreatedAt.Equal(at) || !result.UpdatedAt.Equal(at) {
		t.Fatalf("unexpected payment detail: %+v", result)
	}
	auth := result.X402
	if auth == nil || auth.Version != 2 || auth.Scheme != "exact" || auth.Payer != "test-payer" ||
		auth.Network != "eip155:84532" || auth.Asset != "test-asset" || auth.PayTo != "test-pay-to" ||
		len(auth.Nonce) != 66 || !strings.HasPrefix(auth.Nonce, "0x") || auth.TxHash == nil ||
		*auth.TxHash != "0x"+strings.Repeat("1", 64) || !auth.ValidAfter.Equal(at) || !auth.ValidBefore.Equal(at.Add(time.Minute)) {
		t.Fatalf("unexpected authorization metadata: %+v", auth)
	}
	for _, forbidden := range []string{"signed_payload", "signature", "signature-sentinel", "request-sentinel",
		"prepared-sentinel", "upstream-sentinel", "authorization_preparation", "upstream_response"} {
		if strings.Contains(rec.Body.String(), forbidden) {
			t.Fatalf("detail leaked %q", forbidden)
		}
	}

	events := decode[[]event](t, getPayment(router, path+"/"+settledID+"/events", true))
	if !reflect.DeepEqual(events, result.Events) || len(events) != 2 || events[0].From != nil ||
		events[0].To != "CREATED" || events[0].Note != nil || events[1].From == nil || *events[1].From != "SUBMITTED" ||
		events[1].Event != "settle_ok" || events[1].Note == nil || *events[1].Note != "confirmed" || !events[1].At.Equal(at) {
		t.Fatalf("history = %+v", events)
	}
	lines := getPayment(router, path+"/"+settledID+"/ledger", true)
	postings := decode[[]posting](t, lines)
	if !reflect.DeepEqual(postings, result.Ledger) || len(postings) != 4 ||
		postings[0].EntryID != entryIDs[0] || postings[0].Kind != "reserve" || postings[0].Amount != -42 ||
		postings[0].Account != "agent:"+first+":available" || postings[1].Amount != 42 ||
		postings[2].EntryID != entryIDs[1] || postings[2].Kind != "settle" || postings[2].Amount != -42 || postings[3].Amount != 42 ||
		postings[0].At.IsZero() || !strings.Contains(lines.Body.String(), `"amount":"-42"`) {
		t.Fatalf("ledger = %+v", postings)
	}
	denied := decode[detail](t, getPayment(router, path+"/"+deniedID, true))
	if denied.X402 != nil || denied.Events == nil || denied.Ledger == nil || len(denied.Events)+len(denied.Ledger) != 0 {
		t.Fatalf("expected null authorization and empty resources: %+v", denied)
	}
	for _, suffix := range []string{"/events", "/ledger"} {
		if rec := getPayment(router, path+"/"+deniedID+suffix, true); rec.Code != 200 || rec.Body.String() != "[]" {
			t.Fatalf("empty %s = %d %s", suffix, rec.Code, rec.Body)
		}
	}
}

func setup(t *testing.T) (*pgxpool.Pool, *httpapi.Router, string, string, time.Time) {
	t.Helper()
	db := storetest.MigratedDB(t)
	at := time.Date(2026, time.November, 29, 14, 1, 0, 123456000, time.UTC)
	clk := clock.NewFake(at)
	router := httpapi.NewRouter(httpapi.Deps{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: clk, Ready: httpapi.NewReadiness(),
		Auth: httpapi.NewAuthenticator(agent.NewPostgresRepository(db), config.NewSecret([]byte("test-admin"))),
	})
	NewHandler(db).Register(router.Admin)
	var first, other string
	for name, target := range map[string]*string{"first": &first, "other": &other} {
		if err := db.QueryRow(t.Context(), "INSERT INTO agents(name) VALUES ($1) RETURNING id::text", name).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	return db, router, first, other, at
}

func insertPayment(t *testing.T, db *pgxpool.Pool, id, agentID, service, state string, at time.Time) {
	t.Helper()
	const query = `
INSERT INTO payments (id, agent_id, service_id, idempotency_key, state, decision, denial_reason, request, amount,
                      network, asset, pay_to, payer, nonce, valid_after, valid_before, signed_payload,
                      tx_hash, authorization_preparation, upstream_response, version, created_at, updated_at, settled_at)
VALUES ($1, $2, $3, $1::uuid::text, $4,
        CASE $4 WHEN 'SETTLED' THEN 'allow' WHEN 'DENIED' THEN 'deny' END,
        CASE WHEN $4 = 'DENIED' THEN 'per_tx_max' END,
        '{"private":"request-sentinel"}', 42, 'eip155:84532', 'test-asset', 'test-pay-to', 'test-payer',
        CASE WHEN $4 = 'SETTLED' THEN sha256(convert_to($1::uuid::text, 'UTF8')) END,
        $5, $5::timestamptz + interval '1 minute',
        CASE WHEN $4 = 'SETTLED' THEN to_jsonb('signature-sentinel'::text) END,
        CASE WHEN $4 = 'SETTLED' THEN '0x' || repeat('1', 64) END,
        '{"private":"prepared-sentinel"}', '{"private":"upstream-sentinel"}', 7, $5, $5,
        CASE WHEN $4 = 'SETTLED' THEN $5 END)`
	if _, err := db.Exec(t.Context(), query, id, agentID, service, state, at); err != nil {
		t.Fatal(err)
	}
}

func getPayment(router http.Handler, path string, admin bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if admin {
		req.Header.Set("Authorization", "Bearer test-admin")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("want 200 valid JSON, got %d %s %v", rec.Code, rec.Body, err)
	}
	return body
}

func requireProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code httpapi.Code) {
	t.Helper()
	var problem httpapi.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || rec.Code != status ||
		problem.Code != code || rec.Header().Get("Content-Type") != httpapi.ProblemContentType {
		t.Fatalf("want %d %s, got %d %s %v", status, code, rec.Code, rec.Body, err)
	}
}
