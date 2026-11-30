//go:build integration && unix

package faults_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestKillAtEachCrashPoint(t *testing.T) {
	for _, tc := range []struct {
		hook          string
		before        string
		terminal      string
		event         string
		window        int
		settles       int
		settlesAtKill int
		gateway       bool
	}{
		// RESERVED has no durable authorization yet. With a valid window the recovery worker
		// can prepare and settle it once. A stale signed authorization must be abandoned.
		{hook: "purchase.after_reserve_commit", before: "RESERVED", terminal: "SETTLED", event: "settle_ok", window: 120, settles: 1},
		{hook: "purchase.after_signed_commit", before: "SIGNED", terminal: "FAILED", event: "abandon", window: 40},
		{hook: "purchase.after_submitted_commit", before: "SUBMITTED", terminal: "FAILED", event: "chain_expired_unused", window: 35},
		{
			hook: "gateway.after_settle_before_response", before: "UNKNOWN", terminal: "SETTLED",
			event: "chain_used", window: 120, settles: 1, settlesAtKill: 1, gateway: true,
		},
		{
			hook: "purchase.after_response_before_commit", before: "SUBMITTED", terminal: "SETTLED",
			event: "chain_used", window: 120, settles: 1, settlesAtKill: 1,
		},
	} {
		t.Run(tc.hook, func(t *testing.T) {
			f := newFixture(t, tc.hook, tc.window)
			order := f.order(0)
			status, _, body, err := f.submit(t.Context(), order)
			if tc.gateway {
				f.waitForCrash(f.gateway, "gateway")
				var reply purchaseReply
				if err != nil || status != http.StatusAccepted || json.Unmarshal(body, &reply) != nil ||
					reply.Payment.State != "UNKNOWN" || reply.Payment.Hash != "" || len(reply.Response) != 0 {
					t.Fatalf("surviving API should return a hashless UNKNOWN after gateway SIGKILL: HTTP %d %s (%v)", status, body, err)
				}
				f.waitReady("http://" + f.apiAddr)
			} else {
				if err == nil {
					t.Fatalf("crashed API sent an HTTP response (%d)", status)
				}
				f.waitForCrash(f.api, "api")
			}
			id, state, payer, nonce, hash := f.paymentRow()
			if id == "" || state != tc.before || hash != "" {
				t.Fatalf("after SIGKILL: payment %s state=%s hash=%q, want %s", id, state, hash, tc.before)
			}
			if budget := f.sql("SELECT reserved, spent FROM budgets WHERE agent_id = :'agent';", "agent="+f.agentID); budget != "50000|0" {
				t.Fatalf("expected the crash to leave a hold, got %s", budget)
			}
			minedHash := f.assertMockSettlements(payer, nonce, "", tc.settlesAtKill)
			t.Logf("before recovery: %s, reserved=50000, mock settlements=%d", state, tc.settlesAtKill)

			if tc.before == "SIGNED" {
				eventually(t, "insufficient time to submit the stored signature", 20*time.Second, func() bool {
					return f.sql(`SELECT valid_before < clock_timestamp() + interval '29 seconds'
						FROM payments WHERE id = :'id';`, "id="+id) == "t"
				})
			}
			if tc.gateway {
				// The API already saved UNKNOWN. Let reconciliation complete its live idempotency lease.
				f.startGateway("", "gateway-restarted")
			} else {
				// The API process is dead. Expire just its lease to exercise worker
				// recovery without waiting a minute. The signed expiry is untouched.
				if expired := f.sql(`UPDATE idempotency_keys SET locked_until = clock_timestamp() - interval '1 second'
					WHERE payment_id = :'id' AND status = 'in_progress' RETURNING payment_id;`, "id="+id); expired != id {
					t.Fatalf("did not expire the crashed request's lease: %s", expired)
				}
				f.startAPI("", "api-restarted")
			}
			f.start("agentpayd", "worker", f.env(""), "worker")
			eventually(t, "worker recovery to "+tc.terminal, 65*time.Second, func() bool {
				_, current, _, _, _ := f.paymentRow()
				return current == tc.terminal
			})
			if terminalID := f.assertTerminal(tc.terminal, tc.settles); terminalID != id {
				t.Fatalf("recovery changed payment ID from %s to %s", id, terminalID)
			}
			if minedHash != "" {
				_, _, _, _, confirmedHash := f.paymentRow()
				if confirmedHash != minedHash {
					t.Fatalf("recovery transaction = %s, want original mock settlement %s", confirmedHash, minedHash)
				}
			}
			if count := f.sql("SELECT count(*) FROM payment_events WHERE payment_id = :'id' AND event = :'event';", "id="+id, "event="+tc.event); count != "1" {
				t.Fatalf("recovery events %s = %s, want 1", tc.event, count)
			}
			if tc.settles == 1 {
				f.assertSettledReplay(order, id)
			} else {
				status, headers, _, err := f.submit(t.Context(), order)
				if err != nil || status != http.StatusBadGateway || headers.Get("Idempotent-Replayed") != "true" {
					t.Fatalf("failed payment did not replay after recovery: HTTP %d, %v", status, err)
				}
			}
			t.Logf("after recovery: %s, one %s event, mock settlements=%d, audit clean", tc.terminal, tc.event, tc.settles)
		})
	}

	for _, hook := range []string{
		"outbox.after_publish_before_mark",
		"consumer.after_effect_before_ack",
	} {
		t.Run(hook, func(t *testing.T) {
			t.Skip("documented crash point has no failpoint hook in the M3 runtime")
		})
	}
}
