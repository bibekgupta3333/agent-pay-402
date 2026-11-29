package x402

import (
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
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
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
