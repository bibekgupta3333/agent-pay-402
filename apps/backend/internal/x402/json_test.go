package x402

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// TestParseSettlement: a /settle body is the same JSON as PAYMENT-RESPONSE without base64, and
// gets the same checks, so what the gateway echoes always decodes on the buyer side.
func TestParseSettlement(t *testing.T) {
	want := fixtureSettlement()
	body, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseSettlement(body)
	if err != nil {
		t.Fatalf("ParseSettlement: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsed %+v, want %+v", got, want)
	}
}

func TestParseSettlementRejects(t *testing.T) {
	tx := `"transaction":"` + fixtureTx + `"`
	tests := []struct {
		name, body string
		want       error
	}{
		{"missing success", `{"transaction":"","network":"eip155:84532"}`, ErrInvalid},
		{"null success", `{"success":null,"transaction":"","network":"eip155:84532"}`, ErrInvalid},
		{"missing transaction", `{"success":false,"network":"eip155:84532"}`, ErrInvalid},
		{"null transaction", `{"success":false,"transaction":null,"network":"eip155:84532"}`, ErrInvalid},
		{"success with pending reason", `{"success":true,` + tx + `,"network":"eip155:84532","errorReason":"settlement_pending"}`, ErrInvalid},
		{"wrong network", `{"success":true,` + tx + `,"network":"eip155:8453"}`, ErrNetwork},
		{"success without tx", `{"success":true,"transaction":"","network":"eip155:84532"}`, ErrInvalid},
		{"repeated key", `{"success":false,"success":true,` + tx + `,"network":"eip155:84532"}`, ErrAmbiguousKey},
		{"case variant", `{"Success":true,"success":false,` + tx + `,"network":"eip155:84532"}`, ErrAmbiguousKey},
		{"trailing data", `{"success":true,` + tx + `,"network":"eip155:84532"} {}`, ErrMalformed},
		{"not json", `<html>`, ErrMalformed},
		{"float amount", `{"success":true,` + tx + `,"network":"eip155:84532","amount":0.01}`, ErrMalformed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseSettlement([]byte(tc.body)); !errors.Is(err, tc.want) {
				t.Errorf("ParseSettlement error = %v, want %v", err, tc.want)
			}
			header := base64.StdEncoding.EncodeToString([]byte(tc.body))
			if _, err := DecodeSettlement(header); !errors.Is(err, tc.want) {
				t.Errorf("DecodeSettlement error = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestSettlementDefinite: only a failure with no broadcast and a closed reason may release money (D-17).
func TestSettlementDefinite(t *testing.T) {
	tests := []struct {
		name string
		s    SettlementResponse
		want bool
	}{
		{"success", SettlementResponse{Success: true, Transaction: fixtureTx}, true},
		{"rejected, nothing broadcast", SettlementResponse{ErrorReason: "insufficient_funds"}, true},
		{"failure without reason", SettlementResponse{}, true},
		{"settlement_pending", SettlementResponse{ErrorReason: ReasonSettlementPending, Transaction: fixtureTx}, false},
		{"settlement_pending without tx", SettlementResponse{ErrorReason: ReasonSettlementPending}, false},
		{"consumed nonce", SettlementResponse{ErrorReason: ReasonNonceAlreadyUsed}, false},
		{"unexpected_settle_error", SettlementResponse{ErrorReason: ReasonUnexpectedSettleError}, false},
		{"failure with a tx hash", SettlementResponse{ErrorReason: "invalid_exact_evm_transaction_failed", Transaction: fixtureTx}, false},
	}
	for _, tc := range tests {
		if got := tc.s.Definite(); got != tc.want {
			t.Errorf("%s: Definite() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDecodeJSONRejectsAmbiguousKeys(t *testing.T) {
	var v struct {
		IsValid bool `json:"isValid"`
	}
	if err := DecodeJSON([]byte(`{"isValid":false,"IsValid":true}`), &v); !errors.Is(err, ErrAmbiguousKey) {
		t.Fatalf("err = %v, want ErrAmbiguousKey", err)
	}
	if err := DecodeJSON([]byte(`{"isValid":true,"other":1}`), &v); err != nil || !v.IsValid {
		t.Fatalf("unknown keys must be ignored: err %v, v %+v", err, v)
	}
}
