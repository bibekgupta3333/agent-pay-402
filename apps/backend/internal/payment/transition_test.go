package payment_test

import (
	"errors"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

var states = [...]payment.State{
	payment.StateCreated, payment.StateApproved, payment.StateDenied,
	payment.StateReserved, payment.StateSigned, payment.StateSubmitted,
	payment.StateSettled, payment.StateFailed, payment.StateUnknown,
}

var events = [...]payment.Event{
	payment.EventPolicyAllow, payment.EventPolicyDeny, payment.EventInsufficientBudget,
	payment.EventReserve, payment.EventSign, payment.EventAbandon, payment.EventSubmit,
	payment.EventSettleOK, payment.EventSettleRejected, payment.EventOutcomeUnknown,
	payment.EventChainUsed, payment.EventChainExpiredUnused,
}

func TestNextEveryPair(t *testing.T) {
	type pair struct {
		state payment.State
		event payment.Event
	}
	// D-13, system-design.md §3.
	legal := map[pair]payment.State{
		{payment.StateCreated, payment.EventPolicyAllow}:        payment.StateApproved,
		{payment.StateCreated, payment.EventPolicyDeny}:         payment.StateDenied,
		{payment.StateCreated, payment.EventInsufficientBudget}: payment.StateDenied,
		{payment.StateApproved, payment.EventReserve}:           payment.StateReserved,
		{payment.StateReserved, payment.EventSign}:              payment.StateSigned,
		{payment.StateReserved, payment.EventAbandon}:           payment.StateFailed,
		{payment.StateSigned, payment.EventSubmit}:              payment.StateSubmitted,
		{payment.StateSigned, payment.EventAbandon}:             payment.StateFailed,
		{payment.StateSubmitted, payment.EventSettleOK}:         payment.StateSettled,
		{payment.StateSubmitted, payment.EventSettleRejected}:   payment.StateFailed,
		{payment.StateSubmitted, payment.EventOutcomeUnknown}:   payment.StateUnknown,
		{payment.StateUnknown, payment.EventChainUsed}:          payment.StateSettled,
		{payment.StateUnknown, payment.EventChainExpiredUnused}: payment.StateFailed,
	}

	for _, state := range states {
		for _, event := range events {
			t.Run(string(state)+"/"+string(event), func(t *testing.T) {
				want, allowed := legal[pair{state, event}]
				got, err := payment.Next(state, event)
				if allowed {
					if got != want || err != nil {
						t.Fatalf("Next = (%q, %v), want (%q, nil)", got, err, want)
					}
					return
				}
				if got != "" || !errors.Is(err, payment.ErrIllegalTransition) {
					t.Fatalf("Next = (%q, %v), want empty state and ErrIllegalTransition", got, err)
				}
			})
		}
	}
}

func TestTerminalStatesAreFinal(t *testing.T) {
	for _, state := range []payment.State{payment.StateDenied, payment.StateSettled, payment.StateFailed} {
		for _, event := range events {
			got, err := payment.Next(state, event)
			if got != "" || !errors.Is(err, payment.ErrTerminal) {
				t.Errorf("Next(%q, %q) = (%q, %v), want empty state and ErrTerminal", state, event, got, err)
			}
		}
	}
}

func TestUnknownExitsOnlyViaReconciler(t *testing.T) {
	for _, event := range events {
		got, err := payment.Next(payment.StateUnknown, event)
		switch event {
		case payment.EventChainUsed:
			if got != payment.StateSettled || err != nil {
				t.Errorf("Next(UNKNOWN, %q) = (%q, %v), want (SETTLED, nil)", event, got, err)
			}
		case payment.EventChainExpiredUnused:
			if got != payment.StateFailed || err != nil {
				t.Errorf("Next(UNKNOWN, %q) = (%q, %v), want (FAILED, nil)", event, got, err)
			}
		default:
			if got != "" || err != payment.ErrIllegalTransition {
				t.Errorf("Next(UNKNOWN, %q) = (%q, %v), want empty state and ErrIllegalTransition", event, got, err)
			}
		}
	}
}

func TestNextRejectsUnrecognizedInputs(t *testing.T) {
	for _, tc := range []struct {
		state payment.State
		event payment.Event
	}{
		{"", payment.EventPolicyAllow},
		{"created", payment.EventPolicyAllow},
		{payment.StateCreated, ""},
		{payment.StateCreated, "POLICY_ALLOW"},
	} {
		got, err := payment.Next(tc.state, tc.event)
		if got != "" || err != payment.ErrIllegalTransition {
			t.Errorf("Next(%q, %q) = (%q, %v), want empty state and ErrIllegalTransition", tc.state, tc.event, got, err)
		}
	}
}
