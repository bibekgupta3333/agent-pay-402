//go:build integration && unix

package faults_test

import (
	"context"
	"encoding/json"
	"errors"
	rand "math/rand/v2"
	"net/http"
	"net/http/httptrace"
	"testing"
	"time"
)

func TestFaultVerify5xx(t *testing.T) {
	f := newFixture(t, "", 120)
	f.scenario("verify_5xx")
	f.expectFailedPost(f.order(0))
	f.assertTerminal("FAILED", 0)
}

func TestFaultSlowUpstreamNoSettle(t *testing.T) {
	f := newFixture(t, "", 120)
	// The real merchant delay exceeds the gateway's 20s upstream timeout.
	f.expectFailedPost(f.order(25000))
	f.assertTerminal("FAILED", 0)
}

func TestFaultSettleTimeout(t *testing.T) {
	testAmbiguousSettlement(t, "settle_timeout")
}

func TestFaultSettleLostResponse(t *testing.T) {
	testAmbiguousSettlement(t, "settle_lost_response")
}

type purchaseReply struct {
	Payment struct {
		ID    string
		State string
		Hash  string `json:"tx_hash"`
	}
	Response json.RawMessage
}

func testAmbiguousSettlement(t *testing.T, scenario string) {
	t.Helper()
	f := newFixture(t, "", 120)
	f.scenario(scenario)
	order := f.order(0)
	data := f.expect(http.MethodPost, "http://"+f.apiAddr+purchases, f.apiKey, orderKey, order, http.StatusAccepted)
	var unknown purchaseReply
	if err := json.Unmarshal(data, &unknown); err != nil || unknown.Payment.ID == "" ||
		unknown.Payment.State != "UNKNOWN" || unknown.Payment.Hash != "" || len(unknown.Response) != 0 {
		t.Fatalf("expected hashless UNKNOWN with the merchant body withheld, got %s (%v)", data, err)
	}
	if budget := f.sql("SELECT reserved, spent FROM budgets WHERE agent_id = :'agent';", "agent="+f.agentID); budget != "50000|0" {
		t.Fatalf("ambiguous settlement did not preserve its hold: %s", budget)
	}
	f.start("agentpayd", "worker", f.env(""), "worker")
	eventually(t, "reconciled settlement", 30*time.Second, func() bool {
		_, state, _, _, _ := f.paymentRow()
		return state == "SETTLED"
	})
	id := f.assertTerminal("SETTLED", 1)
	if count := f.sql("SELECT count(*) FROM payment_events WHERE payment_id = :'id' AND event = 'chain_used';", "id="+id); count != "1" {
		t.Fatalf("chain_used events = %s, want 1", count)
	}
	f.assertSettledReplay(order, id)
}

func (f *fixture) expectFailedPost(order string) {
	f.t.Helper()
	data := f.expect(http.MethodPost, "http://"+f.apiAddr+purchases, f.apiKey, orderKey, order, http.StatusBadGateway)
	var problem struct{ Code string }
	if err := json.Unmarshal(data, &problem); err != nil || problem.Code != "payment_failed" {
		f.t.Fatalf("expected payment_failed problem, got %s (%v)", data, err)
	}
}

func (f *fixture) assertSettledReplay(order, id string) {
	f.t.Helper()
	status, headers, data, err := f.submit(f.t.Context(), order)
	var reply purchaseReply
	if err != nil || status != http.StatusOK || headers.Get("Idempotent-Replayed") != "true" ||
		json.Unmarshal(data, &reply) != nil || reply.Payment.ID != id || reply.Payment.State != "SETTLED" || reply.Payment.Hash == "" {
		f.t.Fatalf("expected a terminal replay for %s, got HTTP %d %s (%v)", id, status, data, err)
	}
}

func TestRetryStormNoDuplicateSettlement(t *testing.T) {
	f := newFixture(t, "", 120)
	order := f.order(2500)
	type response struct {
		status int
		body   []byte
		err    error
	}
	first := make(chan response, 1)
	go func() {
		status, _, body, err := f.submit(t.Context(), order)
		first <- response{status, body, err}
	}()
	eventually(t, "original request in SUBMITTED", 10*time.Second, func() bool {
		_, state, _, _, _ := f.paymentRow()
		return state == "SUBMITTED"
	})

	const retries = 50
	results := make(chan response, retries)
	start := make(chan struct{})
	// Fixed seed keeps the chosen disconnects reproducible. Cancel selected
	// clients after their HTTP request was written, with jitter.
	rng := rand.New(rand.NewPCG(402, 3)) //nolint:gosec // G404: reproducible fault-test scheduling
	for range retries {
		disconnect := rng.IntN(2) == 0
		jitter := time.Duration(rng.IntN(4)) * time.Millisecond
		go func() {
			<-start
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if disconnect {
				ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
					if info.Err == nil {
						time.AfterFunc(jitter, cancel)
					}
				}})
			}
			status, _, body, err := f.submit(ctx, order)
			results <- response{status, body, err}
		}()
	}
	close(start)

	disconnected := 0
	for range retries {
		reply := <-results
		if errors.Is(reply.err, context.Canceled) {
			disconnected++
			continue
		}
		if reply.err != nil || (reply.status != http.StatusConflict && reply.status != http.StatusAccepted && reply.status != http.StatusOK) {
			t.Errorf("unexpected retry response HTTP %d: %v", reply.status, reply.err)
		}
		if reply.status == http.StatusConflict {
			var problem struct{ Code string }
			if err := json.Unmarshal(reply.body, &problem); err != nil || problem.Code != "request_in_progress" {
				t.Errorf("conflict for identical request: %s (%v)", reply.body, err)
			}
		}
	}
	if disconnected == 0 {
		t.Error("retry storm did not disconnect any clients")
	}
	if reply := <-first; reply.err != nil || reply.status != http.StatusOK {
		t.Fatalf("original purchase HTTP %d: %v", reply.status, reply.err)
	}
	id := f.assertTerminal("SETTLED", 1)
	f.assertSettledReplay(order, id)
}
