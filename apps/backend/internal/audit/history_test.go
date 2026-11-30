package audit

import (
	"strings"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

func TestPaymentReplay(t *testing.T) {
	type step struct {
		from  payment.State
		to    payment.State
		event payment.Event
	}
	created := step{"", payment.StateCreated, "created"}
	allow := step{payment.StateCreated, payment.StateApproved, payment.EventPolicyAllow}
	reserve := step{payment.StateApproved, payment.StateReserved, payment.EventReserve}
	deny := step{payment.StateCreated, payment.StateDenied, payment.EventPolicyDeny}

	for _, tc := range []struct {
		name  string
		state payment.State
		steps []step
		want  string
	}{
		{"no transitions", payment.StateCreated, nil, ""},
		{"creation marker", payment.StateDenied, []step{created, deny}, ""},
		{"valid transitions", payment.StateReserved, []step{allow, reserve}, ""},
		{"missing history", payment.StateApproved, nil, "history ends at CREATED, stored state is APPROVED"},
		{"duplicate creation marker", payment.StateCreated, []step{created, created}, "event 2"},
		{"incorrect starting state", payment.StateReserved, []step{reserve}, "starts at APPROVED, want CREATED"},
		{"incorrect ending state", payment.StateDenied, []step{{payment.StateCreated, payment.StateDenied, payment.EventPolicyAllow}}, "ends at DENIED, want APPROVED"},
		{"illegal transition", payment.StateReserved, []step{{payment.StateCreated, payment.StateReserved, payment.EventReserve}}, "illegal transition"},
		{"transition from terminal state", payment.StateDenied, []step{deny, {payment.StateDenied, payment.StateApproved, payment.EventPolicyAllow}}, "terminal state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replay := paymentReplay{id: "test", stored: tc.state, current: payment.StateCreated}
			for i, s := range tc.steps {
				var from *string
				if s.from != "" {
					value := string(s.from)
					from = &value
				}
				replay.apply(int64(i+1), from, s.to, s.event)
			}
			found := replay.appendViolation(nil)
			if tc.want == "" {
				if len(found) != 0 {
					t.Fatalf("audit reported %v on valid history", found)
				}
				return
			}
			if len(found) != 1 || found[0].Invariant != "INV-6" || !strings.Contains(found[0].Detail, tc.want) {
				t.Fatalf("audit reported %v, want INV-6 containing %q", found, tc.want)
			}
		})
	}
}
