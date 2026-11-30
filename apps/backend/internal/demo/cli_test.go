package demo

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCLIReportsPlantedCheckFailure(t *testing.T) {
	for _, planted := range []bool{false, true} {
		var paths []string
		client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer test-cli-token" {
				t.Fatalf("unexpected CLI request %s %s", req.Method, req.URL.Path)
			}
			paths = append(paths, req.URL.Path)
			var result any = ResetResult{Agent: Identity{Name: "demo-fixture"}}
			if len(paths) > 1 {
				name := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
				check := Check{Name: "settled_count", Expected: "4", Actual: "4", Passed: true}
				if planted && name == ConcurrentBurst {
					check.Expected, check.Passed = "5", false
				}
				result = Run{Scenario: name, Passed: check.Passed, Checks: []Check{check}}
			}
			var response bytes.Buffer
			if err := json.NewEncoder(&response).Encode(result); err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(&response)}, nil
		})}
		var output bytes.Buffer
		err := RunCLI(t.Context(), "http://sandbox.test", "test-cli-token", client, &output)
		if (err != nil) != planted || len(paths) != 5 || !strings.Contains(output.String(), "settlement-timeout PASS") {
			t.Fatalf("planted=%t err=%v paths=%v output=%s", planted, err, paths, &output)
		}
		if planted && !strings.Contains(output.String(), `FAIL settled_count expected="5" actual="4"`) {
			t.Fatalf("planted failure not printed: %s", &output)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
