package x402

import (
	"encoding/json"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// specPayloadJSON is the PaymentPayload example of x402-protocol.md §3.4 (SPEC §5.2), verbatim.
const specPayloadJSON = `{
  "x402Version": 2,
  "resource": { "url": "https://gw.agentpay.local/demo/weather", "description": "Weather", "mimeType": "application/json" },
  "accepted": {
    "scheme": "exact", "network": "eip155:84532", "amount": "10000",
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
    "payTo": "0x209693Bc6afc0C5328bA36FaF03C514EF312287C",
    "maxTimeoutSeconds": 60, "extra": { "name": "USDC", "version": "2" }
  },
  "payload": {
    "signature": "0x2d6a7588d6acca505cbf0d9a4a227e0c52c6c34008c8e8986a1283259764173608a2ce6496642e377d6da8dbbf5836e9bd15092f9ecab05ded3d6293af148b571c",
    "authorization": {
      "from": "0x857b06519E91e3A54538791bDbb0E22373e36b66",
      "to": "0x209693Bc6afc0C5328bA36FaF03C514EF312287C",
      "value": "10000",
      "validAfter": "1740672089",
      "validBefore": "1740672154",
      "nonce": "0xf3746613c2d920b5fdabc0856f2aeb2d4f88ee6037b8cc5d04a71a4462f13480"
    }
  }
}`

// TestWireFieldNames checks the JSON tags against the spec example: every field lands where the
// spec puts it, and re-marshalling yields the same document.
func TestWireFieldNames(t *testing.T) {
	var p PaymentPayload
	if err := json.Unmarshal([]byte(specPayloadJSON), &p); err != nil {
		t.Fatal(err)
	}
	a := p.Payload.Authorization
	switch {
	case p.X402Version != 2, p.Resource == nil, p.Resource.MimeType != "application/json":
		t.Fatalf("envelope: %+v", p)
	case p.Accepted.Amount != money.Amount(10000), p.Accepted.MaxTimeoutSeconds != 60,
		p.Accepted.PayTo != "0x209693Bc6afc0C5328bA36FaF03C514EF312287C", p.Accepted.Extra.Name != "USDC":
		t.Fatalf("accepted: %+v", p.Accepted)
	case a.Value != 10000, a.ValidAfter != 1740672089, a.ValidBefore != 1740672154,
		a.From != "0x857b06519E91e3A54538791bDbb0E22373e36b66", len(p.Payload.Signature) != 132:
		t.Fatalf("payload: %+v", p.Payload)
	}

	out, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := json.Unmarshal([]byte(specPayloadJSON), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if w, g := mustJSON(t, want), mustJSON(t, got); w != g {
		t.Fatalf("round trip differs:\nwant %s\ngot  %s", w, g)
	}
}

// TestSettlementTransactionAlwaysPresent: "transaction" is required even when empty (x402-protocol.md §10).
func TestSettlementTransactionAlwaysPresent(t *testing.T) {
	out, err := json.Marshal(SettlementResponse{Network: NetworkBaseSepolia})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"success":false,"transaction":"","network":"eip155:84532"}`; string(out) != want {
		t.Fatalf("got %s, want %s", out, want)
	}
}

// mustJSON marshals v; encoding/json sorts map keys, so equal documents give equal strings.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
