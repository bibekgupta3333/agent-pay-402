package config

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
)

const redacted = "[redacted]"

// Secret holds a value that must never be printed or logged. Every formatting path
// (String, GoString, fmt verbs, slog, JSON) yields "[redacted]"; only Reveal returns the value.
type Secret struct {
	value []byte
}

// NewSecret copies b into a Secret.
func NewSecret(b []byte) Secret { return Secret{value: slices.Clone(b)} }

// Reveal returns a copy of the secret value. Call it only where the value is used, never to log it.
func (s Secret) Reveal() []byte { return slices.Clone(s.value) }

// Len is the length of the secret value in bytes.
func (s Secret) Len() int { return len(s.value) }

// IsZero reports whether the secret is unset.
func (s Secret) IsZero() bool { return len(s.value) == 0 }

func (Secret) String() string               { return redacted }
func (Secret) GoString() string             { return redacted }
func (Secret) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, redacted) }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// RedactURL hides the password in a URL's userinfo. A value that does not parse as a URL with a
// scheme (e.g. a libpq keyword string) is redacted entirely, since it may hold a password.
func RedactURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Opaque != "" {
		return redacted // unparseable or opaque (nats:TOKEN@host): print nothing of it
	}
	if u.User == nil && strings.Contains(raw, "@") {
		return redacted // a credential the parser put somewhere else, e.g. nats://to/ken@host
	}
	// Hide the whole userinfo, not just the password: NATS and Redis also accept a bare token as the user.
	if u.User != nil {
		u.User = url.User("xxxxx")
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			if isSecretKey(k) {
				q.Set(k, "xxxxx")
			}
		}
		u.RawQuery = q.Encode()
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// isSecretKey reports whether a query key names a credential (libpq accepts password and sslpassword).
func isSecretKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range []string{"pass", "pwd", "token", "secret", "key", "auth", "cred"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}
