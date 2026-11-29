package x402

import "encoding/json"

// Fixtures built from the worked Base Sepolia example of x402-protocol.md §3.4 (SPEC §5).
// The signature is the spec's full test vector; it recovers to fixturePayer.

const (
	fixturePayer = "0x857b06519E91e3A54538791bDbb0E22373e36b66"
	fixturePayTo = "0x209693Bc6afc0C5328bA36FaF03C514EF312287C"
	fixtureSig   = "0x2d6a7588d6acca505cbf0d9a4a227e0c52c6c34008c8e8986a1283259764173608a2ce6496642e377d6da8dbbf5836e9bd15092f9ecab05ded3d6293af148b571c"
	fixtureNonce = "0xf3746613c2d920b5fdabc0856f2aeb2d4f88ee6037b8cc5d04a71a4462f13480"
	// fixtureTx stands in for the spec's elided "0x1234…cdef".
	fixtureTx = "0x1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
)

func fixtureResource() ResourceInfo {
	return ResourceInfo{URL: "https://gw.agentpay.local/demo/weather", Description: "Weather", MimeType: "application/json"}
}

func fixtureRequirements() PaymentRequirements {
	return PaymentRequirements{
		Scheme:            SchemeExact,
		Network:           NetworkBaseSepolia,
		Amount:            10000,
		Asset:             USDCBaseSepolia,
		PayTo:             fixturePayTo,
		MaxTimeoutSeconds: 60,
		Extra:             Extra{Name: "USDC", Version: "2"},
	}
}

func fixtureRequired() PaymentRequired {
	return PaymentRequired{
		X402Version: Version,
		Error:       "PAYMENT-SIGNATURE header is required",
		Resource:    fixtureResource(),
		Accepts:     []PaymentRequirements{fixtureRequirements()},
	}
}

func fixturePayload() PaymentPayload {
	res := fixtureResource()
	return PaymentPayload{
		X402Version: Version,
		Resource:    &res,
		Accepted:    fixtureRequirements(),
		Payload: ExactPayload{
			Signature: fixtureSig,
			Authorization: Authorization{
				From:        fixturePayer,
				To:          fixturePayTo,
				Value:       10000,
				ValidAfter:  1740672089,
				ValidBefore: 1740672154,
				Nonce:       fixtureNonce,
			},
		},
	}
}

func fixtureSettlement() SettlementResponse {
	return SettlementResponse{Success: true, Transaction: fixtureTx, Network: NetworkBaseSepolia, Payer: fixturePayer}
}

func fixtureSettlementFailure() SettlementResponse {
	return SettlementResponse{ErrorReason: "insufficient_funds", Network: NetworkBaseSepolia, Payer: fixturePayer}
}

// fixturePayloadUnknownKeys echoes a requirement carrying keys we do not model: a facilitator's
// extra.feePayer and a future top-level field. Both must survive a round trip.
func fixturePayloadUnknownKeys() PaymentPayload {
	p := fixturePayload()
	p.Accepted.Extra.Unknown = map[string]json.RawMessage{
		"feePayer": json.RawMessage(`"0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf"`),
	}
	p.Accepted.Unknown = map[string]json.RawMessage{"outputSchema": json.RawMessage(`{"type":"object"}`)}
	return p
}
