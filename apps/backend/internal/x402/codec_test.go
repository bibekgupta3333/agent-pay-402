package x402

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden from the fixtures")

// goldenCase ties a golden file to the fixture it encodes and the decoder that reads it back.
type goldenCase struct {
	name   string
	value  any
	encode func() (string, error)
	decode func(string) (any, error)
}

func goldenCases() []goldenCase {
	return []goldenCase{
		{
			name:   "payment_required",
			value:  fixtureRequired(),
			encode: func() (string, error) { return EncodeRequired(fixtureRequired()) },
			decode: func(h string) (any, error) { return DecodeRequired(h, USDCBaseSepolia) },
		},
		{
			name:   "payment_payload",
			value:  fixturePayload(),
			encode: func() (string, error) { return EncodePayload(fixturePayload()) },
			decode: func(h string) (any, error) { return DecodePayload(h, USDCBaseSepolia) },
		},
		{
			name:   "payment_payload_unknown_keys",
			value:  fixturePayloadUnknownKeys(),
			encode: func() (string, error) { return EncodePayload(fixturePayloadUnknownKeys()) },
			decode: func(h string) (any, error) { return DecodePayload(h, USDCBaseSepolia) },
		},
		{
			name:   "settlement_response",
			value:  fixtureSettlement(),
			encode: func() (string, error) { return EncodeSettlement(fixtureSettlement()) },
			decode: func(h string) (any, error) { return DecodeSettlement(h) },
		},
		{
			name:   "settlement_response_failure",
			value:  fixtureSettlementFailure(),
			encode: func() (string, error) { return EncodeSettlement(fixtureSettlementFailure()) },
			decode: func(h string) (any, error) { return DecodeSettlement(h) },
		},
	}
}

func goldenPath(name string) string { return filepath.Join("testdata", name+".golden") }

// TestEncodeGolden pins the exact header bytes we put on the wire. Run with -update to rewrite.
func TestEncodeGolden(t *testing.T) {
	for _, tc := range goldenCases() {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.encode()
			if err != nil {
				t.Fatal(err)
			}
			if *update {
				if err := os.WriteFile(goldenPath(tc.name), []byte(got+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(goldenPath(tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if got != strings.TrimSuffix(string(want), "\n") {
				t.Fatalf("encoding drifted from %s:\n got %s\nwant %s", goldenPath(tc.name), got, want)
			}
		})
	}
}

// TestDecodeGolden decodes each golden header back into its fixture.
func TestDecodeGolden(t *testing.T) {
	for _, tc := range goldenCases() {
		t.Run(tc.name, func(t *testing.T) {
			b, err := os.ReadFile(goldenPath(tc.name))
			if err != nil {
				t.Fatal(err)
			}
			got, err := tc.decode(strings.TrimSuffix(string(b), "\n"))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.value) {
				t.Fatalf("decoded %+v\nwant    %+v", got, tc.value)
			}
		})
	}
}

// TestDecodeTolerantBase64 accepts unpadded and URL-safe base64 (x402-protocol.md §2, our choice).
func TestDecodeTolerantBase64(t *testing.T) {
	raw, err := json.Marshal(fixturePayload())
	if err != nil {
		t.Fatal(err)
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		got, err := DecodePayload(enc.EncodeToString(raw), USDCBaseSepolia)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !reflect.DeepEqual(got, fixturePayload()) {
			t.Fatalf("decoded %+v", got)
		}
	}
}

// TestEchoAcceptedKeepsUnknownKeys: a requirement decoded from a 402 and echoed as `accepted`
// carries every key the seller sent, because the reference seller deep-compares the two.
func TestEchoAcceptedKeepsUnknownKeys(t *testing.T) {
	advertised := `{"scheme":"exact","network":"eip155:84532","amount":"10000",` +
		`"asset":"0x036CbD53842c5426634e7929541eC2318f3dCF7e","payTo":"0x209693Bc6afc0C5328bA36FaF03C514EF312287C",` +
		`"maxTimeoutSeconds":60,"outputSchema":{"type": "object"},` +
		`"extra":{"name":"USDC","version":"2","feePayer":"0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf","n":[1,"x"]}}`
	h := base64.StdEncoding.EncodeToString([]byte(`{"x402Version":2,"resource":{"url":"https://x"},"accepts":[` + advertised + `]}`))
	r, err := DecodeRequired(h, USDCBaseSepolia)
	if err != nil {
		t.Fatal(err)
	}
	echoed, err := json.Marshal(r.Accepts[0])
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal([]byte(advertised), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(echoed, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("echoed accepted differs:\nsent %s\necho %s", advertised, echoed)
	}
}

func TestUnknownKeyMayNotShadowDeclared(t *testing.T) {
	r := fixtureRequirements()
	r.Extra.Unknown = map[string]json.RawMessage{"Name": json.RawMessage(`"USD Coin"`)}
	if _, err := json.Marshal(r); err == nil {
		t.Fatal("marshal accepted an unknown key that shadows extra.name")
	}
}

// encodeJSON base64-encodes a JSON document after mutating it, to build invalid headers.
func encodeJSON(t *testing.T, v any, mutate func(m map[string]any)) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	mutate(m)
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func accepted(m map[string]any) map[string]any { return m["accepted"].(map[string]any) }

func authorization(m map[string]any) map[string]any {
	return m["payload"].(map[string]any)["authorization"].(map[string]any)
}

// TestDecodePayloadRejects proves every strict check on PAYMENT-SIGNATURE can fail (D-35).
func TestDecodePayloadRejects(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(m map[string]any)
		want   error
	}{
		{"x402Version 1", func(m map[string]any) { m["x402Version"] = 1 }, ErrVersion},
		{"scheme upto", func(m map[string]any) { accepted(m)["scheme"] = "upto" }, ErrScheme},
		{"network base mainnet", func(m map[string]any) { accepted(m)["network"] = "eip155:8453" }, ErrNetwork},
		{"other asset", func(m map[string]any) { accepted(m)["asset"] = fixturePayTo }, ErrAsset},
		{"amount zero", func(m map[string]any) { accepted(m)["amount"] = "0" }, ErrInvalid},
		{"amount decimal", func(m map[string]any) { accepted(m)["amount"] = "0.01" }, ErrMalformed},
		{"amount number", func(m map[string]any) { accepted(m)["amount"] = 10000 }, ErrMalformed},
		{"payTo short", func(m map[string]any) { accepted(m)["payTo"] = "0x1234" }, ErrInvalid},
		{"no maxTimeout", func(m map[string]any) { delete(accepted(m), "maxTimeoutSeconds") }, ErrInvalid},
		{"no extra.name", func(m map[string]any) { delete(accepted(m)["extra"].(map[string]any), "name") }, ErrInvalid},
		{"permit2", func(m map[string]any) { accepted(m)["extra"].(map[string]any)["assetTransferMethod"] = "permit2" }, ErrInvalid},
		{"upfront flow", func(m map[string]any) { accepted(m)["extra"].(map[string]any)["paymentFlow"] = "upfront" }, ErrInvalid},
		{"signature short", func(m map[string]any) { m["payload"].(map[string]any)["signature"] = "0x2d6a" }, ErrInvalid},
		{"from not hex", func(m map[string]any) { authorization(m)["from"] = "0x" + strings.Repeat("z", 40) }, ErrInvalid},
		{"to missing 0x", func(m map[string]any) { authorization(m)["to"] = fixturePayTo[2:] }, ErrInvalid},
		{"value negative", func(m map[string]any) { authorization(m)["value"] = "-10000" }, ErrInvalid},
		{"nonce 31 bytes", func(m map[string]any) { authorization(m)["nonce"] = fixtureNonce[:64] }, ErrInvalid},
		{"validBefore number", func(m map[string]any) { authorization(m)["validBefore"] = 1740672154 }, ErrMalformed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := encodeJSON(t, fixturePayload(), tc.mutate)
			if _, err := DecodePayload(h, USDCBaseSepolia); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDecodeRequiredRejects(t *testing.T) {
	first := func(m map[string]any) map[string]any { return m["accepts"].([]any)[0].(map[string]any) }
	tests := []struct {
		name   string
		mutate func(m map[string]any)
		asset  string
		want   error
	}{
		{"x402Version 1", func(m map[string]any) { m["x402Version"] = 1 }, USDCBaseSepolia, ErrVersion},
		{"no resource url", func(m map[string]any) { m["resource"] = map[string]any{} }, USDCBaseSepolia, ErrInvalid},
		{"empty accepts", func(m map[string]any) { m["accepts"] = []any{} }, USDCBaseSepolia, ErrInvalid},
		{"scheme upto", func(m map[string]any) { first(m)["scheme"] = "upto" }, USDCBaseSepolia, ErrScheme},
		{"v1 network name", func(m map[string]any) { first(m)["network"] = "base-sepolia" }, USDCBaseSepolia, ErrNetwork},
		{"unexpected asset", func(map[string]any) {}, fixturePayTo, ErrAsset},
		{"no expected asset", func(map[string]any) {}, "", ErrAsset},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := encodeJSON(t, fixtureRequired(), tc.mutate)
			if _, err := DecodeRequired(h, tc.asset); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestDecodeRequiredSkipsUnsupported: a seller offering Base mainnet and Base Sepolia is payable;
// only the Base Sepolia entry is kept.
func TestDecodeRequiredSkipsUnsupported(t *testing.T) {
	mainnet := fixtureRequirements()
	mainnet.Network = "eip155:8453"
	mainnet.Asset = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
	sepolia := fixtureRequirements()
	r := fixtureRequired()
	r.Accepts = []PaymentRequirements{mainnet, sepolia}
	h, err := EncodeRequired(r)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeRequired(h, USDCBaseSepolia)
	if err != nil {
		t.Fatal(err)
	}
	if want := []PaymentRequirements{sepolia}; !reflect.DeepEqual(got.Accepts, want) {
		t.Fatalf("accepts = %+v, want only the Base Sepolia entry", got.Accepts)
	}

	r.Accepts = []PaymentRequirements{mainnet}
	if h, err = EncodeRequired(r); err != nil {
		t.Fatal(err)
	}
	_, err = DecodeRequired(h, USDCBaseSepolia)
	if !errors.Is(err, ErrNoSupportedRequirement) || !errors.Is(err, ErrNetwork) {
		t.Fatalf("err = %v, want ErrNoSupportedRequirement wrapping ErrNetwork", err)
	}
}

func TestDecodeRequiredAssetCaseInsensitive(t *testing.T) {
	h, err := EncodeRequired(fixtureRequired())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeRequired(h, strings.ToLower(USDCBaseSepolia)); err != nil {
		t.Fatal(err)
	}
}

// TestDecodeSettlementPending: a non-terminal settlement_pending failure carries the broadcast
// tx hash and must decode, so the reconciler can look it up (x402-protocol.md §6).
func TestDecodeSettlementPending(t *testing.T) {
	want := SettlementResponse{ErrorReason: "settlement_pending", Transaction: fixtureTx, Network: NetworkBaseSepolia, Payer: fixturePayer}
	h, err := EncodeSettlement(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSettlement(h)
	if err != nil {
		t.Fatalf("DecodeSettlement: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %+v, want %+v", got, want)
	}
}

func TestDecodeSettlementRejects(t *testing.T) {
	tests := []struct {
		name   string
		value  SettlementResponse
		mutate func(m map[string]any)
		want   error
	}{
		{"wrong network", fixtureSettlement(), func(m map[string]any) { m["network"] = "eip155:8453" }, ErrNetwork},
		{"success without tx", fixtureSettlement(), func(m map[string]any) { m["transaction"] = "" }, ErrInvalid},
		{"pending without tx", fixtureSettlementFailure(), func(m map[string]any) { m["errorReason"] = "settlement_pending" }, ErrInvalid},
		{"failed settlement with malformed tx", fixtureSettlementFailure(), func(m map[string]any) { m["transaction"] = "not-a-hash" }, ErrInvalid},
		{"bad payer", fixtureSettlement(), func(m map[string]any) { m["payer"] = "0x857b…6b66" }, ErrInvalid},
		{"zero amount", fixtureSettlement(), func(m map[string]any) { m["amount"] = "0" }, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeSettlement(encodeJSON(t, tc.value, tc.mutate)); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestDecodeAmbiguousKeys: encoding/json is case-insensitive and last-wins, so repeated and
// case-variant keys could make us read a different amount than another parser (D-35).
func TestDecodeAmbiguousKeys(t *testing.T) {
	tests := []struct {
		name, old, new string
		want           error
	}{
		{"case-variant duplicate value", `"value": "10000"`, `"value":"1","VALUE":"10000"`, ErrAmbiguousKey},
		{"case-variant only", `"value": "10000"`, `"VALUE": "10000"`, ErrAmbiguousKey},
		{"repeated value", `"value": "10000"`, `"value":"1","value":"10000"`, ErrAmbiguousKey},
		{"case-variant version", `"x402Version": 2`, `"X402Version": 2`, ErrAmbiguousKey},
		{"case-variant extra.name", `"name": "USDC"`, `"NAME": "USDC"`, ErrAmbiguousKey},
		{"repeated key in extensions", `"x402Version": 2`, `"x402Version": 2, "extensions":{"a":1,"a":2}`, ErrAmbiguousKey},
		{"case variants inside extensions are opaque", `"x402Version": 2`, `"x402Version": 2, "extensions":{"a":{"Value":1,"value":2}}`, nil},
		{"unknown key allowed", `"name": "USDC"`, `"name": "USDC", "feePayer": "0x01"`, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(specPayloadJSON, tc.old) {
				t.Fatalf("fixture lacks %s", tc.old)
			}
			doc := strings.Replace(specPayloadJSON, tc.old, tc.new, 1)
			_, err := DecodePayload(base64.StdEncoding.EncodeToString([]byte(doc)), USDCBaseSepolia)
			if tc.want == nil && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDecodeMalformed(t *testing.T) {
	tests := map[string]struct {
		header string
		want   error
	}{
		"empty":          {"", ErrMalformed},
		"not base64":     {"%%%", ErrMalformed},
		"not json":       {base64.StdEncoding.EncodeToString([]byte("hello")), ErrMalformed},
		"json array":     {base64.StdEncoding.EncodeToString([]byte("[]")), ErrMalformed},
		"trailing value": {base64.StdEncoding.EncodeToString([]byte(`{"x402Version":2} {}`)), ErrMalformed},
		"too large":      {strings.Repeat("A", MaxHeaderBytes+1), ErrHeaderTooLarge},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodePayload(tc.header, USDCBaseSepolia); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestEncodeRefusesUnrepresentableAmount(t *testing.T) {
	p := fixturePayload()
	p.Payload.Authorization.Value = money.Max
	if _, err := EncodePayload(p); !errors.Is(err, money.ErrOverflow) {
		t.Fatalf("err = %v, want money.ErrOverflow", err)
	}
}

// FuzzDecodePaymentSignature: decoding never panics, and anything accepted re-encodes to a header
// that decodes to the same value.
func FuzzDecodePaymentSignature(f *testing.F) {
	if h, err := EncodePayload(fixturePayload()); err == nil {
		f.Add(h)
	}
	f.Add("")
	f.Add("e30=")
	f.Fuzz(func(t *testing.T, header string) {
		p, err := DecodePayload(header, USDCBaseSepolia)
		if err != nil {
			return
		}
		h, err := EncodePayload(p)
		if err != nil {
			t.Fatalf("re-encode accepted payload: %v", err)
		}
		again, err := DecodePayload(h, USDCBaseSepolia)
		if err != nil {
			t.Fatalf("decode re-encoded payload: %v", err)
		}
		if !reflect.DeepEqual(p, again) {
			t.Fatalf("round trip changed the payload:\n%+v\n%+v", p, again)
		}
	})
}
