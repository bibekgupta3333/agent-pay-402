package money

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Decimals is the number of decimal places of USDC.
const Decimals = 6

// maxUnitsDigits bounds the canonical units string: 18 digits always fit in int64, 19 may not.
const maxUnitsDigits = 18

// maxEcho is how much of a rejected input an error message repeats.
const maxEcho = 32

// Amount is a count of atomic USDC units: 1 USDC = 1_000_000 units (D-08).
type Amount int64

// Common amounts.
const (
	Zero Amount = 0
	// Unit is one atomic unit (0.000001 USDC).
	Unit Amount = 1
	// USDC is one whole USDC.
	USDC Amount = 1_000_000
	// Max and Min are the largest and smallest representable amounts.
	Max Amount = math.MaxInt64
	Min Amount = math.MinInt64
)

// Errors returned by arithmetic and parsing. Callers match them with errors.Is.
var (
	ErrOverflow    = errors.New("money: amount overflows int64")
	ErrSyntax      = errors.New("money: invalid amount syntax")
	ErrTooPrecise  = errors.New("money: more than 6 decimal places")
	ErrNotPositive = errors.New("money: amount must be positive")
)

// Add returns a+b, or ErrOverflow if the result does not fit in int64.
func Add(a, b Amount) (Amount, error) {
	s := a + b
	// Overflow happened iff both operands have the same sign and the result's sign differs.
	if (a >= 0) == (b >= 0) && (s >= 0) != (a >= 0) {
		return 0, fmt.Errorf("%w: add %d + %d", ErrOverflow, a, b)
	}
	return s, nil
}

// Sub returns a-b, or ErrOverflow if the result does not fit in int64.
func Sub(a, b Amount) (Amount, error) {
	d := a - b
	// Overflow happened iff the operands have different signs and the result's sign differs from a's.
	if (a >= 0) != (b >= 0) && (d >= 0) != (a >= 0) {
		return 0, fmt.Errorf("%w: sub %d - %d", ErrOverflow, a, b)
	}
	return d, nil
}

// Sum adds all amounts, or returns ErrOverflow if any partial sum does not fit in int64.
// Sum of nothing is Zero.
func Sum(amounts ...Amount) (Amount, error) {
	var total Amount
	for _, a := range amounts {
		var err error
		if total, err = Add(total, a); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// Add returns a+b; see the package-level Add.
func (a Amount) Add(b Amount) (Amount, error) { return Add(a, b) }

// Sub returns a-b; see the package-level Sub.
func (a Amount) Sub(b Amount) (Amount, error) { return Sub(a, b) }

// Neg returns -a, or ErrOverflow for Min, whose negation does not fit in int64.
func (a Amount) Neg() (Amount, error) {
	if a == Min {
		return 0, fmt.Errorf("%w: neg %d", ErrOverflow, a)
	}
	return -a, nil
}

// Cmp returns -1 if a < b, 0 if a == b and +1 if a > b.
func (a Amount) Cmp(b Amount) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// Less reports whether a < b.
func (a Amount) Less(b Amount) bool { return a < b }

// IsZero reports whether a == 0.
func (a Amount) IsZero() bool { return a == 0 }

// IsNegative reports whether a < 0.
func (a Amount) IsNegative() bool { return a < 0 }

// IsPositive reports whether a > 0.
func (a Amount) IsPositive() bool { return a > 0 }

// String returns the amount in atomic units as a decimal integer, e.g. "50000" or "-50000".
func (a Amount) String() string { return strconv.FormatInt(int64(a), 10) }

// Format returns the amount in USDC with exactly six decimals, e.g. "0.050000" or "-1.250000".
func (a Amount) Format() string {
	neg := a < 0
	// A uint64 magnitude handles Min, whose absolute value does not fit in int64.
	mag := uint64(a)
	if neg {
		mag = -mag
	}
	whole := strconv.FormatUint(mag/uint64(USDC), 10)
	frac := strconv.FormatUint(mag%uint64(USDC), 10)
	frac = strings.Repeat("0", Decimals-len(frac)) + frac
	if neg {
		return "-" + whole + "." + frac
	}
	return whole + "." + frac
}

// Parse parses a non-negative decimal USDC string such as "0.05", "12" or "1.000001" into atomic units.
// The grammar is DIGITS [ "." DIGITS ]; leading zeros are allowed. It rejects empty input, signs,
// spaces, exponents, a leading or trailing dot (ErrSyntax), more than six decimals (ErrTooPrecise) and
// values above Max (ErrOverflow). Zero is accepted; use ParsePositive at an API boundary.
func Parse(s string) (Amount, error) {
	whole, frac, hasDot := strings.Cut(s, ".")
	w, err := parseDigits(whole)
	if err != nil {
		return 0, fmt.Errorf("%w: parse %s", err, echo(s))
	}
	var f uint64
	if hasDot {
		if !isDigits(frac) {
			return 0, fmt.Errorf("%w: parse %s", ErrSyntax, echo(s))
		}
		if len(frac) > Decimals {
			return 0, fmt.Errorf("%w: parse %s", ErrTooPrecise, echo(s))
		}
		for i := 0; i < Decimals; i++ {
			f *= 10
			if i < len(frac) {
				f += uint64(frac[i] - '0')
			}
		}
	}
	if w > uint64(Max)/uint64(USDC) || w*uint64(USDC)+f > uint64(Max) {
		return 0, fmt.Errorf("%w: parse %s", ErrOverflow, echo(s))
	}
	return Amount(w*uint64(USDC) + f), nil
}

// ParsePositive is Parse that also rejects zero with ErrNotPositive.
func ParsePositive(s string) (Amount, error) {
	return positive(s)(Parse(s))
}

// ParseUnits parses a canonical non-negative count of atomic units such as "50000":
// "0" or 1–18 digits without a leading zero. Anything else is ErrSyntax, more than 18 digits is
// ErrOverflow. Zero is accepted; use ParseUnitsPositive at an API boundary.
func ParseUnits(s string) (Amount, error) {
	if len(s) > maxUnitsDigits && isDigits(s) && s[0] != '0' {
		return 0, fmt.Errorf("%w: parse units %s", ErrOverflow, echo(s))
	}
	if !isCanonicalUnits(s) {
		return 0, fmt.Errorf("%w: parse units %s", ErrSyntax, echo(s))
	}
	v, _ := strconv.ParseInt(s, 10, 64) // ≤ 18 checked digits: cannot fail
	return Amount(v), nil
}

// ParseUnitsPositive is ParseUnits that also rejects zero with ErrNotPositive.
func ParseUnitsPositive(s string) (Amount, error) {
	return positive(s)(ParseUnits(s))
}

// positive returns a check that turns a parsed zero into ErrNotPositive.
func positive(s string) func(Amount, error) (Amount, error) {
	return func(a Amount, err error) (Amount, error) {
		if err != nil {
			return 0, err
		}
		if a == 0 {
			return 0, fmt.Errorf("%w: parse %s", ErrNotPositive, echo(s))
		}
		return a, nil
	}
}

// isCanonicalUnits reports whether s matches ^(0|[1-9][0-9]{0,17})$.
func isCanonicalUnits(s string) bool {
	if s == "0" {
		return true
	}
	return len(s) <= maxUnitsDigits && isDigits(s) && s[0] != '0'
}

// isDigits reports whether s is one or more ASCII digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseDigits parses one or more ASCII digits into a uint64. Unlike strconv it accepts nothing
// else: no sign, no underscores, no base prefix.
func parseDigits(s string) (uint64, error) {
	if !isDigits(s) {
		return 0, ErrSyntax
	}
	var v uint64
	for i := 0; i < len(s); i++ {
		d := uint64(s[i] - '0')
		if v > (math.MaxUint64-d)/10 {
			return 0, ErrOverflow
		}
		v = v*10 + d
	}
	return v, nil
}

// echo quotes s for an error message, truncated to maxEcho bytes.
func echo(s string) string {
	if len(s) > maxEcho {
		return strconv.Quote(s[:maxEcho]) + "..."
	}
	return strconv.Quote(s)
}

// MarshalJSON writes the amount as a JSON string of atomic units, e.g. "50000" (D-08).
// Negative amounts (signed ledger postings) are written with a leading "-".
func (a Amount) MarshalJSON() ([]byte, error) {
	// Refuse what no reader of the wire contract accepts: |a| must fit in 18 digits (D-08).
	if a >= maxWire || a <= -maxWire {
		return nil, fmt.Errorf("money: marshal %d: %w", int64(a), ErrOverflow)
	}
	return []byte(`"` + a.String() + `"`), nil
}

// maxWire is the first magnitude that needs 19 digits, the canonical wire form's limit.
const maxWire Amount = 1_000_000_000_000_000_000

// UnmarshalJSON accepts only a JSON string holding a canonical count of atomic units,
// ^"-?(0|[1-9][0-9]{0,17})"$ with "-0" rejected, so every accepted input re-marshals to the same
// bytes (D-08). The optional "-" lets signed ledger amounts round-trip; inbound request fields must
// still be checked with IsPositive. Numbers, null, escapes and decimal USDC strings are rejected.
func (a *Amount) UnmarshalJSON(b []byte) error {
	s := string(b)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return fmt.Errorf("%w: amount must be a JSON string of atomic units, got %s", ErrSyntax, echo(s))
	}
	units := s[1 : len(s)-1]
	digits, neg := strings.CutPrefix(units, "-")
	v, err := ParseUnits(digits)
	if err != nil {
		return fmt.Errorf("%w: unmarshal %s", errors.Unwrap(err), echo(s))
	}
	if neg {
		if v == 0 {
			return fmt.Errorf("%w: unmarshal %s", ErrSyntax, echo(s))
		}
		v = -v
	}
	*a = v
	return nil
}
