package x402

import (
	"errors"
	"testing"
)

// TestCheckExportsMatchDecode proves the exported checks (used on JSON facilitator bodies) accept a good
// payload and refuse a bad one, like the header decoders do.
func TestCheckExportsMatchDecode(t *testing.T) {
	p := fixturePayload()
	if err := CheckPayload(p, USDCBaseSepolia); err != nil {
		t.Fatalf("CheckPayload(fixture) = %v", err)
	}
	if err := CheckRequirements(p.Accepted, USDCBaseSepolia); err != nil {
		t.Fatalf("CheckRequirements(fixture) = %v", err)
	}
	if err := CheckRequirements(p.Accepted, fixturePayTo); !errors.Is(err, ErrAsset) {
		t.Fatalf("CheckRequirements(other asset) = %v, want ErrAsset", err)
	}
	p.X402Version = 1
	if err := CheckPayload(p, USDCBaseSepolia); !errors.Is(err, ErrVersion) {
		t.Fatalf("CheckPayload(v1) = %v, want ErrVersion", err)
	}
}
