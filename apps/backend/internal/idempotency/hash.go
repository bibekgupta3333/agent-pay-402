package idempotency

import "crypto/sha256"

// HashRequest returns the D-15 hash of the HTTP method, path, and canonical body.
// The caller supplies canonical bytes, so the hash matches the existing purchase contract.
func HashRequest(method, path string, body []byte) [sha256.Size]byte {
	input := make([]byte, 0, len(method)+len(path)+len(body))
	input = append(input, method...)
	input = append(input, path...)
	input = append(input, body...)
	return sha256.Sum256(input)
}
