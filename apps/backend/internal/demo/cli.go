package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// RunCLI runs the four scenarios against a live sandbox and prints every check.
func RunCLI(ctx context.Context, baseURL, adminToken string, client *http.Client, out io.Writer) error {
	base, err := apiOrigin(baseURL)
	if err != nil {
		return fmt.Errorf("AGENTPAY_BASE_URL: %w", err)
	}
	if adminToken == "" {
		return errors.New("demo: AGENTPAY_ADMIN_TOKEN is required")
	}
	bounded, err := noRedirectClient(client)
	if err != nil {
		return err
	}
	var reset ResetResult
	if err := postJSON(ctx, &bounded, base.JoinPath("v1", "admin", "demo", "reset").String(), adminToken, nil, &reset); err != nil {
		return fmt.Errorf("demo reset: %w", err)
	}
	if _, err := fmt.Fprintf(out, "reset %s (budget %s units)\n", reset.Agent.Name, reset.Budget.Limit); err != nil {
		return err
	}
	var failures []error
	for _, name := range []string{ResearchAgent, DuplicateRetry, ConcurrentBurst, SettlementTimeout} {
		var run Run
		if err := postJSON(ctx, &bounded, base.JoinPath("v1", "admin", "demo", "scenarios", name).String(), adminToken, nil, &run); err != nil {
			if _, writeErr := fmt.Fprintf(out, "%s FAIL (%v)\n", name, err); writeErr != nil {
				return errors.Join(err, writeErr)
			}
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			continue
		}
		passed := run.Passed && run.Scenario == name && len(run.Checks) > 0
		for _, check := range run.Checks {
			passed = passed && check.Passed && check.Expected == check.Actual
		}
		if _, err := fmt.Fprintf(out, "%s %s\n", name, statusLabel(passed)); err != nil {
			return err
		}
		for _, check := range run.Checks {
			if _, err := fmt.Fprintf(out, "  %s %s expected=%q actual=%q\n",
				statusLabel(check.Passed && check.Expected == check.Actual), check.Name, check.Expected, check.Actual); err != nil {
				return err
			}
		}
		if !passed {
			failures = append(failures, fmt.Errorf("%s: scenario checks failed", name))
		}
	}
	return errors.Join(failures...)
}

func statusLabel(passed bool) string {
	if passed {
		return "PASS"
	}
	return "FAIL"
}

func postJSON(ctx context.Context, client *http.Client, endpoint, token string, body, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, reader)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("demo: response exceeds 1 MiB")
	}
	return json.Unmarshal(data, result)
}
