//go:build integration

package test_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const failOpenMetric = "agentpay_ratelimit_fail_open_total"

// TestPurchaseSucceedsWhenRedisDown requires a dedicated, idle, mock Compose stack.
// Start the integrated stack with -p agentpay-redis-outage-<suffix> and run:
//
//	AGENTPAY_ADMIN_TOKEN=dev-admin-token AGENTPAY_REDIS_OUTAGE_PROJECT=agentpay-redis-outage-<suffix> go test -tags integration ./test -run '^TestPurchaseSucceedsWhenRedisDown$' -count=1
//
// The test derives the API port from that project, creates and funds two new agents,
// and restarts only its Redis service in cleanup. Use a disposable database.
func TestPurchaseSucceedsWhenRedisDown(t *testing.T) {
	project := os.Getenv("AGENTPAY_REDIS_OUTAGE_PROJECT")
	if project == "" {
		t.Skip("set AGENTPAY_REDIS_OUTAGE_PROJECT to a dedicated mock Compose project")
	}
	if !regexp.MustCompile(`^agentpay-redis-outage-[a-z0-9][a-z0-9_-]*$`).MatchString(project) {
		t.Fatal("AGENTPAY_REDIS_OUTAGE_PROJECT must start with agentpay-redis-outage- and include a unique suffix")
	}
	adminToken := os.Getenv("AGENTPAY_ADMIN_TOKEN")
	if adminToken == "" {
		t.Fatal("set AGENTPAY_ADMIN_TOKEN for the dedicated mock stack")
	}
	stack := outageStack{project: project}
	if mode := stack.mustRun(t, "exec", "-T", "agentpayd", "printenv", "FACILITATOR"); mode != "mock" {
		t.Fatal("the dedicated agentpayd container must run with FACILITATOR=mock")
	}
	redisURL, err := url.Parse(stack.mustRun(t, "exec", "-T", "agentpayd", "printenv", "REDIS_URL"))
	if err != nil || redisURL.Hostname() != "redis" || (redisURL.Port() != "" && redisURL.Port() != "6379") {
		t.Fatal("the dedicated agentpayd container must use the Compose redis service")
	}
	if pong := stack.mustRun(t, "exec", "-T", "redis", "redis-cli", "ping"); pong != "PONG" {
		t.Fatalf("Redis must be healthy before the outage, got %q", pong)
	}
	api := purchaseAPI{
		baseURL: stack.apiURL(t),
		client: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	t.Cleanup(api.client.CloseIdleConnections)
	api.request(t, http.MethodGet, "/readyz", "", "", "", http.StatusOK, nil)
	buyer := fundOutageAgent(t, api, adminToken, "Redis outage buyer", "1000000")
	capped := fundOutageAgent(t, api, adminToken, "Redis outage capped buyer", "100000")
	catalogBefore := outageCatalog(t, api, buyer.APIKey)
	var serviceID string
	for _, service := range catalogBefore {
		if service.Name == "Market data API" && service.Price == "50000" {
			serviceID = service.ID
			break
		}
	}
	if serviceID == "" {
		t.Fatal("catalog lacks the 50000-unit Market data API")
	}
	// A missing idempotency key exercises the healthy limiter without creating a payment.
	headers := api.request(t, http.MethodPost, purchasesPath, buyer.APIKey, "", "", http.StatusBadRequest, nil)
	if headers.Get("RateLimit-Limit") == "" {
		t.Fatal("healthy purchase route did not report its Redis rate limit")
	}
	before := readFailOpenMetric(t, api)
	t.Cleanup(func() { stack.restoreRedis(t) })
	stack.mustRun(t, "stop", "--timeout", "5", "redis")
	if running := stack.mustRun(t, "ps", "--status", "running", "-q", "redis"); running != "" {
		t.Fatal("Redis is still running after compose stop")
	}
	api.request(t, http.MethodGet, "/readyz", "", "", "", http.StatusOK, nil)
	if got := outageCatalog(t, api, buyer.APIKey); !slices.Equal(got, catalogBefore) {
		t.Fatal("catalog changed while Redis was stopped")
	}

	const bulkPurchases = 20
	const cappedPurchases = 2
	body := fmt.Sprintf(`{"service_id":%q,"request":{"method":"GET","path":"/","query":{"ticker":"ETH"}},"max_amount":"50000"}`, serviceID)
	payments := make(map[string]bool, bulkPurchases+cappedPurchases)
	for _, group := range []struct {
		agent smokeAgent
		count int
	}{
		{buyer, bulkPurchases},
		{capped, cappedPurchases},
	} {
		for i := range group.count {
			key := fmt.Sprintf("redis-outage-purchase-%02d", i+1)
			var result purchaseEnvelope
			headers := api.request(t, http.MethodPost, purchasesPath, group.agent.APIKey, key, body, http.StatusOK, &result)
			payment := result.Payment
			if payment.ID == "" || payments[payment.ID] || payment.State != "SETTLED" ||
				payment.ServiceID != serviceID || payment.Amount != "50000" || payment.TxHash == "" ||
				!strings.EqualFold(payment.Payer, group.agent.WalletAddress) ||
				result.Response == nil || result.Response.Status != http.StatusOK {
				t.Fatalf("purchase %s did not return a distinct settlement: %+v", key, payment)
			}
			payments[payment.ID] = true
			if headers.Get("RateLimit-Limit") != "" || headers.Get("Retry-After") != "" {
				t.Fatalf("purchase %s returned limiter headers during the outage", key)
			}
		}
	}
	var problem struct {
		Code string `json:"code"`
	}
	headers = api.request(t, http.MethodPost, purchasesPath, capped.APIKey, "redis-outage-over-budget", body, http.StatusUnprocessableEntity, &problem)
	if problem.Code != "insufficient_budget" || headers.Get("RateLimit-Limit") != "" {
		t.Fatalf("third capped purchase: problem code %q, rate limit %q", problem.Code, headers.Get("RateLimit-Limit"))
	}
	assertOutageBudget(t, api, buyer, "1000000")
	assertOutageBudget(t, api, capped, "100000")

	if delta := readFailOpenMetric(t, api) - before; delta < bulkPurchases+cappedPurchases+1 {
		t.Fatalf("%s increased by %g, want at least %d", failOpenMetric, delta, bulkPurchases+cappedPurchases+1)
	}
	stack.mustRun(t, "exec", "-T", "agentpayd", "/usr/local/bin/app", "audit")
}

func fundOutageAgent(t *testing.T, api purchaseAPI, adminToken, name, amount string) smokeAgent {
	t.Helper()
	agent := api.createAgent(t, adminToken, name)
	api.request(t, http.MethodPost, "/v1/admin/agents/"+agent.Agent.ID+"/fund", adminToken,
		"redis-outage-fund", fmt.Sprintf(`{"amount":%q}`, amount), http.StatusOK, nil)
	return agent
}

func assertOutageBudget(t *testing.T, api purchaseAPI, agent smokeAgent, spent string) {
	t.Helper()
	var budget struct {
		AgentID   string `json:"agent_id"`
		Limit     string `json:"limit"`
		Reserved  string `json:"reserved"`
		Spent     string `json:"spent"`
		Available string `json:"available"`
	}
	api.request(t, http.MethodGet, "/v1/budget", agent.APIKey, "", "", http.StatusOK, &budget)
	if budget.AgentID != agent.Agent.ID || budget.Limit != spent || budget.Spent != spent || budget.Reserved != "0" || budget.Available != "0" {
		t.Fatalf("budget after Redis outage purchases: %+v, want limit and spent of %s with nothing reserved or available", budget, spent)
	}
}

type outageService struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Price string `json:"price"`
}

func outageCatalog(t *testing.T, api purchaseAPI, key string) []outageService {
	t.Helper()
	var catalog struct {
		Data []outageService `json:"data"`
	}
	api.request(t, http.MethodGet, "/v1/services", key, "", "", http.StatusOK, &catalog)
	return catalog.Data
}

func readFailOpenMetric(t *testing.T, api purchaseAPI) float64 {
	t.Helper()
	return readOutageMetric(t, api, failOpenMetric)
}

func readOutageMetric(t *testing.T, api purchaseAPI, metric string) float64 {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, api.baseURL+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := api.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics: HTTP %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[0] == metric {
			value, err := strconv.ParseFloat(fields[1], 64)
			if err != nil {
				t.Fatal(err)
			}
			return value
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	t.Fatalf("/metrics is missing %s", metric)
	return 0
}

type outageStack struct{ project string }

func (s outageStack) apiURL(t *testing.T) string {
	t.Helper()
	binding := s.mustRun(t, "port", "agentpayd", "8080")
	host, port, err := net.SplitHostPort(binding)
	if err != nil {
		t.Fatalf("invalid Compose API port binding %q", binding)
	}
	switch host {
	case "0.0.0.0", "127.0.0.1":
		host = "127.0.0.1"
	case "::", "::1":
		host = "::1"
	default:
		t.Fatalf("Compose API must be published on a local address, got %q", host)
	}
	return "http://" + net.JoinHostPort(host, port)
}

func (s outageStack) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	out, err := s.run(ctx, args...)
	if err != nil {
		t.Fatalf("docker compose %v: %v\n%s", args, err, out)
	}
	return out
}

func (s outageStack) restoreRedis(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := s.run(ctx, "start", "redis"); err != nil {
		t.Errorf("restore Redis in %s: %v\n%s", s.project, err, out)
		return
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if out, err := s.run(ctx, "exec", "-T", "redis", "redis-cli", "ping"); err == nil && out == "PONG" {
			return
		}
		select {
		case <-ctx.Done():
			t.Errorf("Redis in %s did not return PONG after restart", s.project)
			return
		case <-ticker.C:
		}
	}
}

func (s outageStack) run(ctx context.Context, args ...string) (string, error) {
	args = append([]string{"compose", "-p", s.project, "-f", "../infra/compose/docker-compose.yml"}, args...)
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // Validated project and fixed Compose arguments, passed without a shell.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return strings.TrimSpace(stderr.String()), err
	}
	return strings.TrimSpace(string(out)), nil
}
