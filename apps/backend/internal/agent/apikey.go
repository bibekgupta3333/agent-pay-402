package agent

import (
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"io"
	"log/slog"
)

// KeyPrefix starts every agent API key (api-design.md §1.2): "test" because AgentPay runs on
// testnet only (D-06).
const KeyPrefix = "apk_test_"

// KeyRandomBytes is how much randomness an API key carries.
const KeyRandomBytes = 32

// displayChars is how many key characters after KeyPrefix are kept for display.
const displayChars = 4

// keyEncoding is unpadded RFC 4648 base32: no characters that need escaping anywhere.
var keyEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

const redacted = "[redacted]"

// APIKey is a plaintext agent API key. It exists only between generation and the create
// response (D-20); Postgres stores its SHA-256. Every formatting and logging path prints
// "[redacted]", so only an explicit Reveal can put it on the wire.
type APIKey struct{ s string }

// NewAPIKey builds a key from KeyRandomBytes random bytes. Pure: the caller supplies the
// randomness (crypto/rand outside tests).
func NewAPIKey(random [KeyRandomBytes]byte) APIKey {
	return APIKey{s: KeyPrefix + keyEncoding.EncodeToString(random[:])}
}

// Reveal returns the key. The only caller is the create response.
func (k APIKey) Reveal() string { return k.s }

// Hash is what the database stores and looks up (sha256 of the whole key, as AgentAuth computes it).
func (k APIKey) Hash() [32]byte { return sha256.Sum256([]byte(k.s)) }

// DisplayPrefix is the non-secret start of the key ("apk_test_5J3m") kept for display.
func (k APIKey) DisplayPrefix() string {
	n := min(len(k.s), len(KeyPrefix)+displayChars)
	return k.s[:n]
}

// IsZero reports whether k holds no key.
func (k APIKey) IsZero() bool { return k.s == "" }

func (APIKey) String() string               { return redacted }
func (APIKey) GoString() string             { return redacted }
func (APIKey) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, redacted) }
func (APIKey) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (APIKey) MarshalText() ([]byte, error) { return []byte(redacted), nil }
