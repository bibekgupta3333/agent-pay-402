//go:build integration

package test_test

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDemoSettlementTimeout(t *testing.T) {
	base := strings.TrimRight(os.Getenv("AGENTPAY_DEMO_API"), "/")
	if base == "" {
		t.Skip("set AGENTPAY_DEMO_API to a disposable mock stack with demo mode enabled")
	}
	token := os.Getenv("AGENTPAY_ADMIN_TOKEN")
	if token == "" {
		token = "dev-admin-token"
	}
	api := purchaseAPI{baseURL: base, client: &http.Client{Timeout: 75 * time.Second}}
	t.Cleanup(api.client.CloseIdleConnections)

	var run struct {
		Scenario string
		Passed   bool
		Checks   []struct {
			Name   string
			Actual string
			Passed bool
		}
	}
	api.request(t, http.MethodPost, "/v1/admin/demo/scenarios/settlement-timeout", token, "", "", http.StatusOK, &run)
	if run.Scenario != "settlement-timeout" || !run.Passed {
		t.Fatalf("timeout demo checks did not pass: %+v", run)
	}
	want := map[string]string{
		"initial_state":          "UNKNOWN",
		"reserved_while_unknown": "50000",
		"reconciled_state":       "SETTLED",
		"terminal_replay":        "true",
		"mock_settlements":       "1",
	}
	for _, check := range run.Checks {
		if expected, required := want[check.Name]; required {
			if !check.Passed || check.Actual != expected {
				t.Fatalf("check %s = %+v, want %s", check.Name, check, expected)
			}
			delete(want, check.Name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing checks: %v", want)
	}
}
