package idempotency

import (
	"encoding/hex"
	"testing"
)

func TestHashRequest(t *testing.T) {
	const method, path, body = "POST", "/v1/purchases", `{"service_id":"demo","quantity":1}`
	hash := HashRequest(method, path, []byte(body))
	const want = "5a6ab9219fa3775e524578b0d983d4ea7084b5fc41635d5fb0cb3616baff0bea"
	if got := hex.EncodeToString(hash[:]); got != want {
		t.Fatalf("purchase hash = %s, want %s", got, want)
	}

	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"another body", method, path, `{"service_id":"demo","quantity":2}`},
		{"another path", method, "/v1/fund", body},
		{"another method", "PUT", path, body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if HashRequest(tc.method, tc.path, []byte(tc.body)) == hash {
				t.Fatal("changed request has the original hash")
			}
		})
	}
}
