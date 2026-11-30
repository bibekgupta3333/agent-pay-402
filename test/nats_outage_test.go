//go:build integration

package test_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// TestOutboxDrainsAfterNatsOutage requires an idle, disposable mock Compose
// project named agentpay-nats-outage-<suffix>, with AGENTPAY_ADMIN_TOKEN set.
// It stops and restores only that project's NATS service.
func TestOutboxDrainsAfterNatsOutage(t *testing.T) {
	project := os.Getenv("AGENTPAY_NATS_OUTAGE_PROJECT")
	if project == "" {
		t.Skip("set AGENTPAY_NATS_OUTAGE_PROJECT to a dedicated mock Compose project")
	}
	if !regexp.MustCompile(`^agentpay-nats-outage-[a-z0-9][a-z0-9_-]*$`).MatchString(project) {
		t.Fatal("AGENTPAY_NATS_OUTAGE_PROJECT must start with agentpay-nats-outage- and include a unique suffix")
	}
	token := os.Getenv("AGENTPAY_ADMIN_TOKEN")
	if token == "" {
		t.Fatal("set AGENTPAY_ADMIN_TOKEN for the dedicated mock project")
	}
	stack := outageStack{project: project}
	if stack.mustRun(t, "exec", "-T", "agentpayd", "printenv", "FACILITATOR") != "mock" ||
		stack.mustRun(t, "exec", "-T", "agentpayd", "printenv", "NATS_URL") != "nats://nats:4222" {
		t.Fatal("the dedicated app must use the mock facilitator and its own Compose NATS service")
	}
	api := purchaseAPI{baseURL: stack.apiURL(t), client: &http.Client{
		Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	t.Cleanup(api.client.CloseIdleConnections)
	api.request(t, http.MethodGet, "/readyz", "", "", "", http.StatusOK, nil)

	const batchSize = 10
	const buyerCount = 5
	const count = batchSize * buyerCount
	buyers := make([]smokeAgent, 0, buyerCount)
	for range buyerCount {
		buyers = append(buyers, fundOutageAgent(t, api, token, "NATS outage buyer", "500000"))
	}
	var serviceID string
	for _, service := range outageCatalog(t, api, buyers[0].APIKey) {
		if service.Name == "Market data API" && service.Price == "50000" {
			serviceID = service.ID
			break
		}
	}
	if serviceID == "" {
		t.Fatal("catalog lacks the 50000-unit Market data API")
	}

	var initialStreamCount int
	waitOutbox(t, func() bool {
		var ok bool
		initialStreamCount, ok = natsStreamCount(t, stack)
		return ok
	})
	var overview struct {
		TxCount int `json:"tx_count"`
	}
	api.request(t, http.MethodGet, "/v1/admin/stats/overview?days=7", token, "", "", http.StatusOK, &overview)
	initialTransactions := overview.TxCount

	initial := outageDatabaseCounts(t, stack)
	if initial.pending != 0 {
		t.Fatalf("dedicated stack already has %d pending events", initial.pending)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if out, err := stack.run(ctx, "start", "nats"); err != nil {
			t.Errorf("restore NATS: %v\n%s", err, out)
		}
	})
	stack.mustRun(t, "stop", "--timeout", "5", "nats")
	if running := stack.mustRun(t, "ps", "--status", "running", "-q", "nats"); running != "" {
		t.Fatal("NATS is still running after compose stop")
	}

	body := fmt.Sprintf(`{"service_id":%q,"request":{"method":"GET","path":"/","query":{"ticker":"ETH"}},"max_amount":"50000"}`, serviceID)
	ids := make(map[string]bool, count)
	for _, buyer := range buyers {
		for index := range batchSize {
			key := fmt.Sprintf("nats-outage-%02d", index+1)
			var result purchaseEnvelope
			api.request(t, http.MethodPost, purchasesPath, buyer.APIKey, key, body, http.StatusOK, &result)
			if result.Payment.State != "SETTLED" || result.Payment.ID == "" || result.Payment.TxHash == "" || ids[result.Payment.ID] {
				t.Fatalf("purchase while NATS was down did not settle once: %+v", result.Payment)
			}
			ids[result.Payment.ID] = true
		}
		assertOutageBudget(t, api, buyer, "500000")
	}
	waitOutbox(t, func() bool { return readOutageMetric(t, api, "agentpay_outbox_pending") == count })

	stack.mustRun(t, "start", "nats")
	waitOutbox(t, func() bool {
		now := outageDatabaseCounts(t, stack)
		return now.pending == 0 && now.published == initial.published+count &&
			now.stats == initial.stats+count && now.audit == initial.audit+count &&
			now.auditRows == initial.auditRows+count && now.deadLetters == initial.deadLetters
	})
	if messages, ok := natsStreamCount(t, stack); !ok || messages != initialStreamCount+count {
		t.Fatalf("event stream has %d messages, want %d", messages, initialStreamCount+count)
	}
	waitOutbox(t, func() bool { return readOutageMetric(t, api, "agentpay_outbox_pending") == 0 })
	waitOutbox(t, func() bool {
		key := "agentpay:cache:stats:overview:v1:" + time.Now().UTC().Format(time.DateOnly) + ":7"
		cached := stack.mustRun(t, "exec", "-T", "redis", "redis-cli", "--raw", "GET", key)
		return json.Unmarshal([]byte(cached), &overview) == nil && overview.TxCount == initialTransactions+count
	})
	stack.mustRun(t, "exec", "-T", "agentpayd", "/usr/local/bin/app", "audit")
}

type eventCounts struct {
	pending, published, stats, audit, auditRows, deadLetters int
}

func outageDatabaseCounts(t *testing.T, stack outageStack) eventCounts {
	t.Helper()
	const query = `
SELECT (SELECT count(*) FROM outbox_events WHERE published_at IS NULL),
       (SELECT count(*) FROM outbox_events WHERE published_at IS NOT NULL),
       (SELECT count(*) FROM processed_events WHERE consumer = 'stats'),
       (SELECT count(*) FROM processed_events WHERE consumer = 'audit-sink'),
       (SELECT count(*) FROM audit_sink_events),
       (SELECT count(*) FROM event_dead_letters)`
	out := stack.mustRun(t, "exec", "-T", "postgres", "psql", "-U", "agentpay", "-d", "agentpay", "-XAt", "-F", " ", "-c", query)
	var c eventCounts
	if _, err := fmt.Sscan(out, &c.pending, &c.published, &c.stats, &c.audit, &c.auditRows, &c.deadLetters); err != nil {
		t.Fatalf("read outbox and consumer counts: %v", err)
	}
	return c
}

func natsStreamCount(t *testing.T, stack outageStack) (int, bool) {
	t.Helper()
	out := stack.mustRun(t, "exec", "-T", "nats", "wget", "-qO-", "http://127.0.0.1:8222/jsz?accounts=true&streams=true")
	var overview struct {
		Accounts []struct {
			Streams []struct {
				Name  string `json:"name"`
				State struct {
					Messages json.Number `json:"messages"`
				} `json:"state"`
			} `json:"stream_detail"`
		} `json:"account_details"`
	}
	if err := json.Unmarshal([]byte(out), &overview); err != nil {
		t.Fatal(err)
	}
	for _, account := range overview.Accounts {
		for _, stream := range account.Streams {
			if stream.Name == "AGENTPAY_EVENTS" {
				count, err := strconv.Atoi(stream.State.Messages.String())
				if err != nil {
					t.Fatal(err)
				}
				return count, true
			}
		}
	}
	return 0, false
}

func waitOutbox(t *testing.T, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("outbox condition was not met within 30s at %v", t.Name())
		case <-ticker.C:
		}
	}
}
