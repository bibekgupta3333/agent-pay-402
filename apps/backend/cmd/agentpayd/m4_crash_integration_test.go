//go:build integration && unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/events"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/store/storetest"
)

const (
	m4RelayHook    = "outbox.after_publish_before_mark"
	m4ConsumerHook = "consumer.after_effect_before_ack"
	m4FixtureAdmin = "m4-crash-test-admin" // Local, dedicated test process.
	m4PurchaseKey  = "m4-crash-test-purchase"
)

// TestKillAtEachM4CrashPoint runs the two event-worker cases from testing.md §5.2.
// The private fixture uses the same split-process SIGKILL pattern as test/faults.
func TestKillAtEachM4CrashPoint(t *testing.T) {
	bin := os.Getenv("AGENTPAY_FAULT_BIN_DIR")
	dbURL := os.Getenv("AGENTPAY_M4_CRASH_DATABASE_URL")
	natsURL := os.Getenv("AGENTPAY_M4_CRASH_NATS_URL")
	if dbURL == "" && natsURL == "" {
		t.Skip("set AGENTPAY_FAULT_BIN_DIR and the two private AGENTPAY_M4_CRASH_*_URL settings")
	}
	if bin == "" || dbURL == "" || natsURL == "" {
		t.Fatal("the M4 crash test requires failpoint binaries and private Postgres and JetStream URLs")
	}
	parsedDB := privateM4URL(t, dbURL, "postgres", "postgresql")
	privateM4URL(t, natsURL, "nats")
	t.Setenv("DATABASE_URL", dbURL)
	bin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}

	for _, hook := range []string{m4RelayHook, m4ConsumerHook} {
		t.Run(hook, func(t *testing.T) {
			f := newM4CrashFixture(t, bin, parsedDB, natsURL)
			paymentID := f.settlePurchase()
			before := f.outboxState(paymentID)
			if before.id == "" || before.published || before.attempts != 0 {
				t.Fatalf("before worker startup: %+v, want one fresh outbox row", before)
			}
			target := ""
			if hook == m4ConsumerHook {
				target = events.StatsConsumer
			}
			crashed := f.startWorker("worker-crash", hook, target)
			crashed.requireSIGKILL(t)
			f.requireStreamEvent(before.id)

			if hook == m4RelayHook {
				row := f.outboxState(paymentID)
				if row.id != before.id || row.published || !row.leased || row.attempts != 1 {
					t.Fatalf("after PubAck and SIGKILL: %+v, want the original row still leased and unpublished", row)
				}
				t.Logf("before restart: stream has one event %s, Postgres unpublished, lease attempt 1", row.id)
				f.startWorker("worker-restarted", "", "")
				waitM4(t, "lease expiry and republish mark", 50*time.Second, func(context.Context) bool {
					row = f.outboxState(paymentID)
					return row.published && !row.leased && row.attempts == 2
				})
				f.requireStreamEvent(before.id)
				t.Logf("after restart: published on attempt 2 with the original event ID and one stored stream message")
			} else {
				processedAt, refreshedAt := f.statsTimes(before.id)
				info := f.statsConsumerInfo()
				if info.NumAckPending != 1 || info.Delivered.Consumer != 1 || info.AckFloor.Consumer != 0 {
					t.Fatalf("before restart: stats delivery=%d ack-floor=%d pending=%d, want 1/0/1",
						info.Delivered.Consumer, info.AckFloor.Consumer, info.NumAckPending)
				}
				t.Logf("before restart: stats effect committed for event %s with delivery 1 still unacknowledged", before.id)
				f.startWorker("worker-restarted", "", "")
				waitM4(t, "stats redelivery and acknowledgement", 50*time.Second, func(context.Context) bool {
					info = f.statsConsumerInfo()
					return info.AckFloor.Consumer == 2 && info.NumAckPending == 0
				})
				afterProcessed, afterRefreshed := f.statsTimes(before.id)
				if !processedAt.Equal(afterProcessed) || !refreshedAt.Equal(afterRefreshed) {
					t.Fatalf("redelivery changed processed/effect timestamps: %s/%s -> %s/%s",
						processedAt, refreshedAt, afterProcessed, afterRefreshed)
				}
				t.Logf("after restart: stats acknowledged delivery 2 and kept the original dedupe and effect timestamps")
			}

			waitM4(t, "published outbox and both eligible consumers", 10*time.Second, func(ctx context.Context) bool {
				var processed int
				err := f.pool.QueryRow(ctx, `
SELECT count(*) FROM processed_events WHERE event_id = $1 AND consumer IN ('stats', 'audit-sink')`, before.id).Scan(&processed)
				return err == nil && processed == 2 && f.outboxState(paymentID).published
			})
			f.requireStreamEvent(before.id)
			f.requireTerminalAndAudit(paymentID, before.id)
		})
	}
}

type m4CrashFixture struct {
	t                  *testing.T
	bin, dir           string
	pool               *pgxpool.Pool
	js                 jetstream.JetStream
	dbURL, natsURL     string
	redisURL           string
	api, gateway, mock string
	merchant           string
	client             *http.Client
	agentID            string
}

func newM4CrashFixture(t *testing.T, bin string, parsedDB *url.URL, natsURL string) *m4CrashFixture {
	t.Helper()
	pool := storetest.MigratedDB(t)
	db := *parsedDB
	db.Path, db.RawPath = "/"+pool.Config().ConnConfig.Database, ""
	dbQuery := db.Query()
	for _, key := range []string{"dbname", "database"} {
		if dbQuery.Has(key) {
			dbQuery.Set(key, pool.Config().ConnConfig.Database)
		}
	}
	db.RawQuery = dbQuery.Encode()
	conn, err := nats.Connect(natsURL, nats.Timeout(3*time.Second))
	if err != nil {
		t.Fatal("connect to private JetStream")
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	for _, stream := range []string{events.StreamName, events.FailureStreamName} {
		if _, err := js.Stream(t.Context(), stream); !errors.Is(err, jetstream.ErrStreamNotFound) {
			t.Fatalf("private JetStream must start without %s: %v", stream, err)
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, stream := range []string{events.StreamName, events.FailureStreamName} {
			if err := js.DeleteStream(ctx, stream); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
				t.Errorf("delete fixture stream %s: %v", stream, err)
			}
		}
	})

	addrs := m4LoopbackAddresses(t)
	// A fixture-owned socket provides a safely unavailable Redis endpoint.
	redis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = redis.Close() })
	f := &m4CrashFixture{
		t: t, bin: bin, dir: t.TempDir(), pool: pool, js: js, dbURL: db.String(), natsURL: natsURL,
		redisURL: "redis://" + redis.Addr().String() + "/0",
		api:      "http://" + addrs[0], gateway: "http://" + addrs[1],
		merchant: "http://" + addrs[2], mock: "http://" + addrs[3],
		client: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	t.Cleanup(f.client.CloseIdleConnections)
	if _, err := pool.Exec(t.Context(), `
UPDATE services SET upstream_url = $1 WHERE gateway_path = '/paid/market-data'`, f.merchant+"/market-data"); err != nil {
		t.Fatal(err)
	}
	f.start("demo-merchant", "merchant", []string{"MERCHANT_ADDR=" + addrs[2]})
	f.start("mockfacilitator", "mock", []string{"MOCKFAC_ADDR=" + addrs[3], "MOCKFAC_SCENARIOS=true"})
	f.start("agentpayd", "gateway", f.env("", ""), "gateway")
	f.start("agentpayd", "api", f.env("", ""), "api")
	for _, endpoint := range []string{f.merchant, f.mock, f.gateway, f.api} {
		waitM4(t, "readiness of "+endpoint, 10*time.Second, func(ctx context.Context) bool {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/readyz", nil)
			if err != nil {
				return false
			}
			resp, err := f.client.Do(req)
			if err != nil {
				return false
			}
			_ = resp.Body.Close()
			return resp.StatusCode == http.StatusOK
		})
	}
	return f
}

func privateM4URL(t *testing.T, raw string, schemes ...string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil || u.Port() == "" || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("use a private loopback service URL with an explicit port")
	}
	admitted := false
	for _, s := range schemes {
		admitted = admitted || u.Scheme == s
	}
	if !admitted || u.Query().Has("host") || u.Query().Has("hostaddr") || u.Query().Has("port") || u.Query().Has("service") {
		t.Fatal("invalid private service URL")
	}
	return u
}

func m4LoopbackAddresses(t *testing.T) [4]string {
	t.Helper()
	var addrs [4]string
	for i := range addrs {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		addrs[i] = ln.Addr().String()
	}
	return addrs
}

func (f *m4CrashFixture) env(hook, target string) []string {
	return append(os.Environ(),
		"DATABASE_URL="+f.dbURL, "NATS_URL="+f.natsURL, "REDIS_URL="+f.redisURL,
		"API_ADDR="+strings.TrimPrefix(f.api, "http://"), "GATEWAY_ADDR="+strings.TrimPrefix(f.gateway, "http://"),
		"WORKER_ADDR=127.0.0.1:0", "GATEWAY_INTERNAL_URL="+f.gateway, "GATEWAY_PUBLIC_URL="+f.gateway,
		"FACILITATOR=mock", "FACILITATOR_URL="+f.mock, "CHAIN_RPC_URL="+f.mock+"/rpc",
		"NETWORK=eip155:84532", "AGENTPAY_MASTER_KEY=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"AGENTPAY_ADMIN_TOKEN="+m4FixtureAdmin, "AGENTPAY_FAILPOINT="+hook, "AGENTPAY_FAILPOINT_TARGET="+target,
	)
}

type m4Process struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error // Read after done closes.
}

func (f *m4CrashFixture) start(binary, label string, env []string, args ...string) *m4Process {
	f.t.Helper()
	logPath := filepath.Join(f.dir, label+".log")
	file, err := os.Create(logPath) //nolint:gosec // Fixed labels in the fixture's private temp directory.
	if err != nil {
		f.t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(f.bin, binary), args...) //nolint:gosec // Opt-in local binaries, no shell.
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = file, file
	err = cmd.Start()
	_ = file.Close()
	if err != nil {
		f.t.Fatal(err)
	}
	p := &m4Process{cmd: cmd, done: make(chan struct{})}
	go func() { p.err = cmd.Wait(); close(p.done) }()
	f.t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Kill()
			<-p.done
		}
		if f.t.Failed() {
			if data, err := os.ReadFile(logPath); err == nil { //nolint:gosec // Reads only the fixture's process log.
				f.t.Logf("%s: %s", label, data[max(0, len(data)-4000):])
			}
		}
	})
	return p
}

func (f *m4CrashFixture) startWorker(label, hook, target string) *m4Process {
	return f.start("agentpayd", label, f.env(hook, target), "worker")
}

func (p *m4Process) requireSIGKILL(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
		var exit *exec.ExitError
		if errors.As(p.err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signal() == syscall.SIGKILL {
				t.Logf("worker pid %d exited with SIGKILL", p.cmd.Process.Pid)
				return
			}
		}
		t.Fatalf("expected SIGKILL, got %v", p.err)
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not hit the failpoint")
	}
}

func (f *m4CrashFixture) settlePurchase() string {
	f.t.Helper()
	var agent struct {
		Agent struct{ ID string } `json:"agent"`
		Key   string              `json:"api_key"`
	}
	f.post(f.api+"/v1/admin/agents", m4FixtureAdmin, "", `{"name":"M4 crash buyer"}`, http.StatusCreated, &agent)
	if agent.Agent.ID == "" || agent.Key == "" {
		f.t.Fatal("agent response has no ID or key")
	}
	f.agentID = agent.Agent.ID
	f.post(f.api+"/v1/admin/agents/"+f.agentID+"/fund", m4FixtureAdmin, "m4-crash-fund",
		`{"amount":"50000"}`, http.StatusOK, nil)
	var serviceID string
	if err := f.pool.QueryRow(f.t.Context(), "SELECT id FROM services WHERE gateway_path = '/paid/market-data'").Scan(&serviceID); err != nil {
		f.t.Fatal(err)
	}
	body := fmt.Sprintf(`{"service_id":%q,"request":{"method":"GET","path":"/","query":{"ticker":"ETH"}},"max_amount":"50000"}`, serviceID)
	var reply struct {
		Payment struct{ ID, State string } `json:"payment"`
	}
	f.post(f.api+"/v1/purchases", agent.Key, m4PurchaseKey, body, http.StatusOK, &reply)
	if reply.Payment.ID == "" || reply.Payment.State != "SETTLED" {
		f.t.Fatalf("purchase did not settle before worker startup: %+v", reply.Payment)
	}
	return reply.Payment.ID
}

func (f *m4CrashFixture) post(endpoint, token, key, body string, status int, result any) {
	f.t.Helper()
	//nolint:gosec // Endpoint belongs to a fixture-owned loopback process.
	req, err := http.NewRequestWithContext(f.t.Context(), http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	//nolint:gosec // Requests go only to the fixture processes, with redirects disabled.
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status {
		f.t.Fatalf("POST %s: HTTP %d, want %d (request ID %q)", endpoint, resp.StatusCode, status, resp.Header.Get("X-Request-ID"))
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			f.t.Fatal(err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
}

type m4OutboxState struct {
	id                string
	published, leased bool
	attempts          int
}

func (f *m4CrashFixture) outboxState(paymentID string) m4OutboxState {
	f.t.Helper()
	var row m4OutboxState
	if err := f.pool.QueryRow(f.t.Context(), `
SELECT id::text, published_at IS NOT NULL, claimed_until IS NOT NULL, publish_attempts
FROM outbox_events WHERE payment_id = $1 AND type = 'payment.settled'`, paymentID).
		Scan(&row.id, &row.published, &row.leased, &row.attempts); err != nil {
		f.t.Fatal(err)
	}
	return row
}

func (f *m4CrashFixture) requireStreamEvent(id string) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 3*time.Second)
	defer cancel()
	s, err := f.js.Stream(ctx, events.StreamName)
	if err != nil {
		f.t.Fatal(err)
	}
	info, err := s.Info(ctx)
	if err != nil || info.State.Msgs != 1 || info.State.FirstSeq != info.State.LastSeq {
		f.t.Fatalf("event stream info = %+v, %v, want one stored message", info, err)
	}
	msg, err := s.GetMsg(ctx, info.State.FirstSeq)
	if err != nil || msg.Header.Get(nats.MsgIdHdr) != id || msg.Subject != "agentpay.events.payment.settled" {
		f.t.Fatalf("stream message = %+v, %v, want payment.settled with ID %s", msg, err, id)
	}
}

func (f *m4CrashFixture) statsTimes(id string) (time.Time, time.Time) {
	f.t.Helper()
	var processed, refreshed time.Time
	if err := f.pool.QueryRow(f.t.Context(), `
SELECT p.processed_at, s.refreshed_at FROM processed_events p CROSS JOIN payment_event_stats s
WHERE p.consumer = 'stats' AND p.event_id = $1 AND s.singleton AND s.snapshot->>'settled_amount' = '50000'`, id).
		Scan(&processed, &refreshed); err != nil {
		f.t.Fatal(err)
	}
	return processed, refreshed
}

func (f *m4CrashFixture) statsConsumerInfo() *jetstream.ConsumerInfo {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 3*time.Second)
	defer cancel()
	c, err := f.js.Consumer(ctx, events.StreamName, events.StatsConsumer)
	if err != nil {
		f.t.Fatal(err)
	}
	info, err := c.Info(ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return info
}

func (f *m4CrashFixture) requireTerminalAndAudit(paymentID, eventID string) {
	f.t.Helper()
	var state, payer, nonce, hash string
	var reserved, spent int64
	var payments, emitted, audited int
	err := f.pool.QueryRow(f.t.Context(), `
SELECT p.state, p.payer, encode(p.nonce, 'hex'), p.tx_hash, b.reserved, b.spent,
       (SELECT count(*) FROM payments WHERE agent_id = p.agent_id),
       (SELECT count(*) FROM outbox_events WHERE payment_id = p.id),
       (SELECT count(*) FROM audit_sink_events WHERE event_id = $2)
FROM payments p JOIN budgets b ON b.agent_id = p.agent_id WHERE p.id = $1 AND p.agent_id = $3`,
		paymentID, eventID, f.agentID).Scan(&state, &payer, &nonce, &hash, &reserved, &spent, &payments, &emitted, &audited)
	if err != nil || state != "SETTLED" || reserved != 0 || spent != 50000 || payments != 1 || emitted != 1 || audited != 1 {
		f.t.Fatalf("terminal state=%s reserved=%d spent=%d payments=%d outbox=%d audit-sink=%d err=%v",
			state, reserved, spent, payments, emitted, audited, err)
	}
	const usedTopic = "0x98de503528ee59b575ef0c0a2576a82497bfc029a5685b209e9ec333479b10a5"
	payerTopic := "0x000000000000000000000000" + strings.TrimPrefix(strings.ToLower(payer), "0x")
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"eth_getLogs","params":[{"fromBlock":"earliest","toBlock":"latest","topics":[%q,%q,%q]}]}`,
		usedTopic, payerTopic, "0x"+nonce)
	var chain struct {
		Result []struct {
			Hash string `json:"transactionHash"`
		}
		Error json.RawMessage
	}
	f.post(f.mock+"/rpc", "", "", body, http.StatusOK, &chain)
	if len(chain.Error) != 0 || len(chain.Result) != 1 || chain.Result[0].Hash != hash {
		f.t.Fatalf("expected one mock settlement for nonce matching %s, got %+v", hash, chain)
	}
	ctx, cancel := context.WithTimeout(f.t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "agentpayd"), "audit") //nolint:gosec // Fixed command on the private fixture.
	cmd.Env = f.env("", "")
	if data, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("audit: %v\n%s", err, data)
	}
	f.t.Logf("payment remained SETTLED with one mock settlement for its nonce, one audit-sink row, and a clean financial audit")
}

func waitM4(t *testing.T, target string, timeout time.Duration, check func(context.Context) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for !check(ctx) {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", target)
		case <-ticker.C:
		}
	}
}
