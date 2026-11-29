// Package ids makes and checks the UUIDv7 identifiers of every row the API exposes
// (api-design.md §1.1, data-model.md). Stdlib only (D-29).
package ids

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"time"
)

// NewV7 returns a RFC 9562 version 7 UUID for now: 48 bits of Unix milliseconds, then 74 random
// bits read from rnd. IDs from a later millisecond sort after earlier ones; within one
// millisecond their order is random (no monotonic counter). Cursors therefore order by
// created_at first and use the id only as a tie-breaker, which needs uniqueness, not order.
// now comes from clock.Clock (D-32); rnd is crypto/rand.Reader outside tests.
func NewV7(now time.Time, rnd io.Reader) (string, error) {
	var u [16]byte
	if _, err := io.ReadFull(rnd, u[6:]); err != nil {
		return "", fmt.Errorf("uuid random bits: %w", err)
	}
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(max(now.UnixMilli(), 0))) // the low 48 bits are the timestamp
	copy(u[:6], ms[2:])
	u[6] = 0x70 | u[6]&0x0f // version 7
	u[8] = 0x80 | u[8]&0x3f // RFC 9562 variant
	return format(u), nil
}

// format writes u in the canonical 8-4-4-4-12 lowercase form. Pure.
func format(u [16]byte) string {
	var b [36]byte
	hex.Encode(b[0:8], u[0:4])
	b[8] = '-'
	hex.Encode(b[9:13], u[4:6])
	b[13] = '-'
	hex.Encode(b[14:18], u[6:8])
	b[18] = '-'
	hex.Encode(b[19:23], u[8:10])
	b[23] = '-'
	hex.Encode(b[24:36], u[10:16])
	return string(b[:])
}

// Valid reports whether s is a canonical lowercase UUID (any version). Handlers and stores
// check it before a query, so a malformed path parameter is a 404, never a Postgres cast
// error and a 500. Pure.
func Valid(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}
