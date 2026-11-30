package policy_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/policy"
)

func TestPolicyValidation(t *testing.T) {
	const configured = `{"per_purchase_max":"200000","daily_limit":"500000"}`
	for _, tt := range []struct {
		name, input, encoded string
	}{
		{"configured", configured, configured},
		{"omitted", `{}`, `{}`},
		{"null limits", `{"per_purchase_max":null,"daily_limit":null}`, `{}`},
		{"zero cap", `{"daily_limit":"0"}`, `{"daily_limit":"0"}`},
		{"largest cap", `{"daily_limit":"999999999999999999"}`, `{"daily_limit":"999999999999999999"}`},
		{"null policy", `null`, ""},
		{"non-object", `[]`, ""},
		{"trailing object", `{}{}`, ""},
		{"unknown field", `{"allowlist":[]}`, ""},
		{"different casing", `{"DAILY_LIMIT":"1"}`, ""},
		{"duplicate field", `{"daily_limit":null,"daily_limit":"1"}`, ""},
		{"negative", `{"daily_limit":"-1"}`, ""},
		{"number", `{"per_purchase_max":1}`, ""},
		{"decimal", `{"daily_limit":"0.01"}`, ""},
		{"leading zero", `{"daily_limit":"01"}`, ""},
		{"overflow", `{"daily_limit":"1000000000000000000"}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			initial := money.Amount(200000)
			p := policy.Policy{PerPurchaseMax: &initial}
			err := json.Unmarshal([]byte(tt.input), &p)
			if tt.encoded == "" {
				if err == nil {
					t.Fatal("accepted invalid policy")
				}
				if p.PerPurchaseMax != &initial || initial != 200000 || p.DailyLimit != nil {
					t.Fatalf("invalid input changed policy: %+v", p)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tt.encoded {
				t.Fatalf("encoded = %s, want %s", encoded, tt.encoded)
			}
		})
	}

	negative := -money.Unit
	if err := (policy.Policy{PerPurchaseMax: &negative}).Validate(); !errors.Is(err, money.ErrSyntax) {
		t.Fatalf("Validate negative cap = %v, want ErrSyntax", err)
	}
	tooLarge := money.Max
	if err := (policy.Policy{DailyLimit: &tooLarge}).Validate(); !errors.Is(err, money.ErrOverflow) {
		t.Fatalf("Validate out-of-range cap = %v, want ErrOverflow", err)
	}
}
