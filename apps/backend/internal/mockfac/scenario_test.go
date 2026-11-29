package mockfac_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/mockfac"
)

func withScenarios(d *mockfac.Deps) { d.Scenarios = true }

func TestScenarioEndpointValidates(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		want int
	}{
		{"ok", []byte(`{"name":"ok"}`), http.StatusOK},
		{"ok with count", []byte(`{"name":"ok","count":3}`), http.StatusOK},
		{"unknown name", []byte(`{"name":"settle_5xx"}`), http.StatusBadRequest},
		{"wrong case", []byte(`{"name":"OK"}`), http.StatusBadRequest},
		{"empty name", []byte(`{}`), http.StatusBadRequest},
		{"negative count", []byte(`{"name":"ok","count":-1}`), http.StatusBadRequest},
		{"unknown key", []byte(`{"name":"ok","scenario":"ok"}`), http.StatusBadRequest},
		{"not json", []byte(`ok`), http.StatusBadRequest},
		{"trailing data", []byte(`{"name":"ok"} {"name":"ok"}`), http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, fac, _ := newTestRouter(t, withScenarios)
			if code := do(t, r, http.MethodPost, "/_scenario", tc.body, nil); code != tc.want {
				t.Fatalf("status %d, want %d", code, tc.want)
			}
			if s, _ := fac.Scenario(); s != mockfac.ScenarioOK {
				t.Fatalf("scenario = %q after %s", s, tc.body)
			}
		})
	}
}

func TestScenarioEndpointRecordsCount(t *testing.T) {
	r, fac, _ := newTestRouter(t, withScenarios)
	var got mockfac.ScenarioRequest
	if code := do(t, r, http.MethodPost, "/_scenario", []byte(`{"name":"ok","count":2}`), &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if s, n := fac.Scenario(); s != mockfac.ScenarioOK || n != 2 || got.Name != "ok" || got.Count != 2 {
		t.Fatalf("scenario = %q/%d, response %+v", s, n, got)
	}
}

// TestScenarioEndpointOffByDefault: without MOCKFAC_SCENARIOS the route does not exist.
func TestScenarioEndpointOffByDefault(t *testing.T) {
	r, _, _ := newTestRouter(t)
	if code := do(t, r, http.MethodPost, "/_scenario", []byte(`{"name":"ok"}`), nil); code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", code)
	}
}

func TestParseScenario(t *testing.T) {
	if s, err := mockfac.ParseScenario("ok"); err != nil || s != mockfac.ScenarioOK {
		t.Fatalf("ParseScenario(ok) = %q, %v", s, err)
	}
	if _, err := mockfac.ParseScenario("verify_5xx"); !errors.Is(err, mockfac.ErrUnknownScenario) {
		t.Fatalf("ParseScenario(verify_5xx) err = %v", err)
	}
}
