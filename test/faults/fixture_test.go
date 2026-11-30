//go:build integration && unix

package faults_test

import (
	"bytes"
	"context"
	"crypto/rand"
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
)

const (
	adminToken = "fault-suite-local-admin"
	orderKey   = "fault-suite-purchase"
	purchases  = "/v1/purchases"
	usedTopic  = "0x98de503528ee59b575ef0c0a2576a82497bfc029a5685b209e9ec333479b10a5"
)

type fixture struct {
	t           *testing.T
	bin         string
	databaseURL string
	redisURL    string
	apiAddr     string
	gatewayAddr string
	merchantURL string
	mockURL     string
	dir         string
	client      *http.Client
	api         *process
	gateway     *process
	agentID     string
	apiKey      string
}

type process struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error // Read only after done closes.
}

func newFixture(t *testing.T, failpoint string, authWindow int) *fixture {
	t.Helper()
	bin, databaseURL, redis := os.Getenv("AGENTPAY_FAULT_BIN_DIR"), os.Getenv("DATABASE_URL"), os.Getenv("REDIS_URL")
	if bin == "" {
		t.Skip("set AGENTPAY_FAULT_BIN_DIR to binaries built with -tags failpoint")
	}
	if databaseURL == "" || redis == "" {
		t.Fatal("the fault suite requires disposable DATABASE_URL and REDIS_URL services")
	}
	bin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	db, err := url.Parse(databaseURL)
	if err != nil || (db.Scheme != "postgres" && db.Scheme != "postgresql") {
		t.Fatal("DATABASE_URL must be a PostgreSQL URL")
	}
	name := "fault_" + strings.ToLower(rand.Text())
	psql(t.Context(), t, databaseURL, "CREATE DATABASE "+name)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		psql(ctx, t, databaseURL, "DROP DATABASE "+name+" WITH (FORCE)")
	})
	db.Path, db.RawPath = "/"+name, ""

	addrs := loopbackAddresses(t, 4)
	f := &fixture{
		t: t, bin: bin, databaseURL: db.String(), redisURL: redis,
		apiAddr: addrs[0], gatewayAddr: addrs[1],
		merchantURL: "http://" + addrs[2], mockURL: "http://" + addrs[3],
		dir: t.TempDir(), client: &http.Client{Timeout: 35 * time.Second},
	}
	t.Cleanup(f.client.CloseIdleConnections)
	f.runCLI("migrate")
	f.sql(`UPDATE services SET upstream_url = :'merchant', max_timeout_seconds = :'window'
		WHERE gateway_path = '/paid/market-data'`, "merchant="+f.merchantURL+"/market-data", fmt.Sprintf("window=%d", authWindow))

	f.start("demo-merchant", "merchant", []string{"MERCHANT_ADDR=" + addrs[2]})
	f.start("mockfacilitator", "mockfacilitator", []string{"MOCKFAC_ADDR=" + addrs[3], "MOCKFAC_SCENARIOS=true"})
	f.waitReady(f.merchantURL)
	f.waitReady(f.mockURL)
	gatewayHook, apiHook := "", failpoint
	if strings.HasPrefix(failpoint, "gateway.") {
		gatewayHook, apiHook = failpoint, ""
	}
	f.startGateway(gatewayHook, "gateway")
	f.startAPI(apiHook, "api")
	f.fundAgent()
	return f
}

func loopbackAddresses(t *testing.T, count int) []string {
	t.Helper()
	listeners := make([]net.Listener, 0, count)
	defer func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}()
	addrs := make([]string, 0, count)
	for range count {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, listener)
		addrs = append(addrs, listener.Addr().String())
	}
	return addrs
}

func (f *fixture) env(failpoint string) []string {
	gateway := "http://" + f.gatewayAddr
	return []string{
		"DATABASE_URL=" + f.databaseURL,
		"REDIS_URL=" + f.redisURL,
		// The payment fault suite exercises the polling recovery backstop on a private database.
		"NATS_URL=nats://127.0.0.1:1",
		"WORKER_ADDR=127.0.0.1:0",
		"RATE_LIMIT_RATE=1000",
		"RATE_LIMIT_BURST=100",
		"API_ADDR=" + f.apiAddr,
		"GATEWAY_ADDR=" + f.gatewayAddr,
		"GATEWAY_INTERNAL_URL=" + gateway,
		"GATEWAY_PUBLIC_URL=" + gateway,
		"FACILITATOR=mock",
		"FACILITATOR_URL=" + f.mockURL,
		"CHAIN_RPC_URL=" + f.mockURL + "/rpc",
		"NETWORK=eip155:84532",
		"AGENTPAY_MASTER_KEY=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"AGENTPAY_ADMIN_TOKEN=" + adminToken,
		"AGENTPAY_FAILPOINT=" + failpoint,
	}
}

func (f *fixture) start(binary, label string, env []string, args ...string) *process {
	f.t.Helper()
	logPath := filepath.Join(f.dir, label+".log")
	logFile, err := os.Create(logPath) //nolint:gosec // G304: fixed labels in this fixture's temporary directory
	if err != nil {
		f.t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(f.bin, binary), args...) //nolint:gosec // G204: local test binaries and fixed arguments without a shell
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	err = cmd.Start()
	_ = logFile.Close()
	if err != nil {
		f.t.Fatal(err)
	}
	p := &process{cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	f.t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = p.cmd.Process.Kill()
			<-p.done
		}
		if f.t.Failed() {
			if logs, err := os.ReadFile(logPath); err == nil { //nolint:gosec // G304: reads only the fixture's own process log
				const limit = 5000
				f.t.Logf("%s output tail:\n%s", label, logs[max(0, len(logs)-limit):])
			}
		}
	})
	return p
}

func (f *fixture) startAPI(failpoint, label string) {
	f.t.Helper()
	f.api = f.start("agentpayd", label, f.env(failpoint), "api")
	f.waitReady("http://" + f.apiAddr)
}

func (f *fixture) startGateway(failpoint, label string) {
	f.t.Helper()
	f.gateway = f.start("agentpayd", label, f.env(failpoint), "gateway")
	f.waitReady("http://" + f.gatewayAddr)
}

func (f *fixture) waitReady(baseURL string) {
	f.t.Helper()
	eventually(f.t, "readiness at "+baseURL, 15*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(f.t.Context(), time.Second)
		defer cancel()
		status, _, _, err := f.request(ctx, http.MethodGet, baseURL+"/readyz", "", "", "")
		return err == nil && status == http.StatusOK
	})
}

func (f *fixture) waitForCrash(p *process, role string) {
	f.t.Helper()
	select {
	case <-p.done:
		var exit *exec.ExitError
		if errors.As(p.err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signal() == syscall.SIGKILL {
				f.t.Logf("%s pid %d exited with SIGKILL", role, p.cmd.Process.Pid)
				return
			}
		}
		f.t.Fatalf("expected failpoint SIGKILL from %s, got %v", role, p.err)
	case <-time.After(5 * time.Second):
		f.t.Fatalf("%s did not exit at the failpoint", role)
	}
}

func (f *fixture) runCLI(mode string) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "agentpayd"), mode) //nolint:gosec // G204: only the fixture migrate and audit subcommands
	cmd.Env = append(os.Environ(), f.env("")...)
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("agentpayd %s: %v\n%s", mode, err, out)
	}
}

func psql(ctx context.Context, t *testing.T, url, query string, vars ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := []string{"--no-psqlrc", "--quiet", "--tuples-only", "--no-align", "--set=ON_ERROR_STOP=1", "--dbname", url}
	for _, variable := range vars {
		args = append(args, "--set", variable)
	}
	cmd := exec.CommandContext(ctx, "psql", args...) //nolint:gosec // G204: database URL and psql variables are separate arguments without a shell
	cmd.Stdin = strings.NewReader(query + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("psql: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) sql(query string, vars ...string) string {
	f.t.Helper()
	return psql(f.t.Context(), f.t, f.databaseURL, query, vars...)
}

func (f *fixture) request(ctx context.Context, method, target, token, key, body string) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, data, err
}

func (f *fixture) fundAgent() {
	f.t.Helper()
	var created struct {
		Agent  struct{ ID string }
		APIKey string `json:"api_key"`
	}
	data := f.expect(http.MethodPost, "http://"+f.apiAddr+"/v1/admin/agents", adminToken, "",
		`{"name":"M3 fault suite buyer"}`, http.StatusCreated)
	if err := json.Unmarshal(data, &created); err != nil || created.Agent.ID == "" || created.APIKey == "" {
		f.t.Fatal("agent creation did not return an ID and API key")
	}
	f.agentID, f.apiKey = created.Agent.ID, created.APIKey
	f.expect(http.MethodPost, "http://"+f.apiAddr+"/v1/admin/agents/"+f.agentID+"/fund", adminToken, "fixture-fund",
		`{"amount":"1000000"}`, http.StatusOK)
}

func (f *fixture) expect(method, target, token, key, body string, wantStatus int) []byte {
	f.t.Helper()
	status, headers, data, err := f.request(f.t.Context(), method, target, token, key, body)
	if err != nil || status != wantStatus {
		f.t.Fatalf("%s %s: status=%d want=%d, request_id=%s, error=%v",
			method, target, status, wantStatus, headers.Get("X-Request-Id"), err)
	}
	return data
}

func (f *fixture) scenario(name string) {
	f.t.Helper()
	body := fmt.Sprintf(`{"name":%q,"count":1}`, name)
	f.expect(http.MethodPost, f.mockURL+"/_scenario", "", "", body, http.StatusOK)
}

func (f *fixture) order(delayMS int) string {
	f.t.Helper()
	serviceID := f.sql("SELECT id FROM services WHERE gateway_path = '/paid/market-data';")
	if serviceID == "" {
		f.t.Fatal("market data service missing from fixture")
	}
	return fmt.Sprintf(`{"service_id":%q,"request":{"method":"GET","path":"/","query":{"ticker":"ETH","delay_ms":"%d"}},"max_amount":"50000"}`, serviceID, delayMS)
}

func (f *fixture) submit(ctx context.Context, body string) (int, http.Header, []byte, error) {
	return f.request(ctx, http.MethodPost, "http://"+f.apiAddr+purchases, f.apiKey, orderKey, body)
}

func eventually(t *testing.T, what string, timeout time.Duration, check func() bool) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if check() {
			return
		}
		select {
		case <-t.Context().Done():
			t.Fatalf("canceled waiting for %s", what)
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", what)
		case <-tick.C:
		}
	}
}

// paymentRow returns the single payment associated with the agent and storm key.
func (f *fixture) paymentRow() (id, state, payer, nonce, hash string) {
	f.t.Helper()
	value := f.sql(`SELECT id, state, payer, COALESCE(encode(nonce, 'hex'), ''), COALESCE(tx_hash, '')
		FROM payments WHERE agent_id = :'agent' AND idempotency_key = :'key';`, "agent="+f.agentID, "key=purchase/"+orderKey)
	if value == "" {
		return "", "", "", "", ""
	}
	fields := strings.Split(value, "|")
	if len(fields) != 5 || strings.Contains(value, "\n") {
		f.t.Fatalf("expected one durable payment for the key, got %q", value)
	}
	return fields[0], fields[1], fields[2], fields[3], fields[4]
}

func (f *fixture) assertTerminal(wantState string, wantSettles int) string {
	f.t.Helper()
	id, state, payer, nonce, hash := f.paymentRow()
	if id == "" || state != wantState || (hash != "") != (wantSettles == 1) {
		f.t.Fatalf("durable payment = %s %s hash=%q, want %s and settlement=%t", id, state, hash, wantState, wantSettles == 1)
	}
	if count := f.sql("SELECT count(*) FROM payments WHERE agent_id = :'agent';", "agent="+f.agentID); count != "1" {
		f.t.Fatalf("durable payments for the buyer = %s, want 1", count)
	}
	budget := f.sql("SELECT reserved, spent FROM budgets WHERE agent_id = :'agent';", "agent="+f.agentID)
	if want := fmt.Sprintf("0|%d", wantSettles*50000); budget != want {
		f.t.Fatalf("reserved|spent = %s, want %s", budget, want)
	}
	journal := f.sql("SELECT count(*) FROM journal_entries WHERE payment_id = :'id' AND kind = 'settle';", "id="+id)
	if journal != fmt.Sprint(wantSettles) {
		f.t.Fatalf("settlement journal entries = %s, want %d", journal, wantSettles)
	}
	f.assertMockSettlements(payer, nonce, hash, wantSettles)
	f.runCLI("audit")
	return id
}

func (f *fixture) assertMockSettlements(payer, nonce, hash string, want int) string {
	f.t.Helper()
	topics := []string{usedTopic}
	if payer != "" {
		topics = append(topics, "0x"+strings.Repeat("0", 24)+strings.TrimPrefix(strings.ToLower(payer), "0x"))
	}
	encodedTopics, err := json.Marshal(topics)
	if err != nil {
		f.t.Fatal(err)
	}
	query := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"eth_getLogs","params":[{"fromBlock":"earliest","toBlock":"latest","topics":%s}]}`, encodedTopics)
	data := f.expect(http.MethodPost, f.mockURL+"/rpc", "", "", query, http.StatusOK)
	var reply struct {
		Result []struct {
			TransactionHash string
			Topics          []string
		}
		Error json.RawMessage
	}
	if err := json.Unmarshal(data, &reply); err != nil || len(bytes.TrimSpace(reply.Error)) > 0 || reply.Result == nil {
		f.t.Fatalf("mock RPC returned invalid log response: %s (%v)", data, err)
	}
	if len(reply.Result) != want {
		f.t.Fatalf("mock settlements for payer = %+v, want %d", reply.Result, want)
	}
	if want == 0 {
		return ""
	}
	log := reply.Result[0]
	if log.TransactionHash == "" || (hash != "" && log.TransactionHash != hash) ||
		len(log.Topics) != 3 || log.Topics[2] != "0x"+nonce {
		f.t.Fatalf("mock settlement = %+v, want transaction %q and nonce %s", log, hash, nonce)
	}
	return log.TransactionHash
}
