package x402

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// ErrTimestamp is returned for a validAfter/validBefore that is not a canonical decimal string.
var ErrTimestamp = errors.New("x402: invalid timestamp")

// maxTimestampDigits keeps a Timestamp inside int64: 18 digits always fit.
const maxTimestampDigits = 18

// Timestamp is a Unix time in whole seconds, written on the wire as a decimal string such as
// "1740672154" (x402-protocol.md §3: "all amounts and timestamps are decimal strings").
type Timestamp int64

// TimestampOf returns t truncated to whole seconds.
func TimestampOf(t time.Time) Timestamp { return Timestamp(t.Unix()) }

// Time returns the timestamp as a time.Time in UTC.
func (ts Timestamp) Time() time.Time { return time.Unix(int64(ts), 0).UTC() }

// String returns the decimal form, e.g. "1740672154".
func (ts Timestamp) String() string { return strconv.FormatInt(int64(ts), 10) }

// MarshalJSON writes the timestamp as a JSON string. Negative values are refused.
func (ts Timestamp) MarshalJSON() ([]byte, error) {
	if ts < 0 {
		return nil, fmt.Errorf("%w: marshal %d", ErrTimestamp, int64(ts))
	}
	return []byte(`"` + ts.String() + `"`), nil
}

// UnmarshalJSON accepts only a JSON string matching ^"(0|[1-9][0-9]{0,17})"$, so every accepted
// input re-marshals to the same bytes. Numbers, signs, leading zeros and null are rejected.
// Rejecting leading zeros is interop-safe: the spec says "decimal string" and the reference
// senders (Go strconv/big.Int, TypeScript BigInt/String) all emit canonical decimals, as does
// money.Amount for amounts.
func (ts *Timestamp) UnmarshalJSON(b []byte) error {
	s := string(b)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' || !isCanonicalUint(s[1:len(s)-1]) {
		return fmt.Errorf("%w: %.32q", ErrTimestamp, s)
	}
	v, _ := strconv.ParseInt(s[1:len(s)-1], 10, 64) // ≤ 18 checked digits: cannot fail
	*ts = Timestamp(v)
	return nil
}

// isCanonicalUint reports whether s is "0" or 1–18 digits without a leading zero.
func isCanonicalUint(s string) bool {
	if s == "0" {
		return true
	}
	if s == "" || len(s) > maxTimestampDigits || s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
