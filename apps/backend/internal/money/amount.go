package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
)

// Decimals is the number of decimal places of USDC.
const Decimals = 6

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
	ErrOverflow   = errors.New("money: amount overflows int64")
	ErrSyntax     = errors.New("money: invalid amount syntax")
	ErrTooPrecise = errors.New("money: more than 6 decimal places")
)

// Add returns a+b, or ErrOverflow if the result does not fit in int64.
func Add(a, b Amount) (Amount, error) {
	s := a + b
	// Overflow happened iff both operands have the same sign and the result's sign differs.
	if (a >= 0) == (b >= 0) && (s >= 0) != (a >= 0) {
		return 0, fmt.Errorf("add %d + %d: %w", a, b, ErrOverflow)
	}
	return s, nil
}

// Sub returns a-b, or ErrOverflow if the result does not fit in int64.
func Sub(a, b Amount) (Amount, error) {
	d := a - b
	// Overflow happened iff the operands have different signs and the result's sign differs from a's.
	if (a >= 0) != (b >= 0) && (d >= 0) != (a >= 0) {
		return 0, fmt.Errorf("sub %d - %d: %w", a, b, ErrOverflow)
	}
	return d, nil
}

// Add returns a+b; see the package-level Add.
func (a Amount) Add(b Amount) (Amount, error) { return Add(a, b) }

// Sub returns a-b; see the package-level Sub.
func (a Amount) Sub(b Amount) (Amount, error) { return Sub(a, b) }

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
	for len(frac) < Decimals {
		frac = "0" + frac
	}
	if neg {
		return "-" + whole + "." + frac
	}
	return whole + "." + frac
}

// Parse parses a non-negative decimal USDC string such as "0.05", "12" or "1.000001" into atomic units.
// The grammar is DIGITS [ "." DIGITS ]. It rejects empty input, signs, spaces, exponents, a leading or
// trailing dot, more than six decimals (ErrTooPrecise) and values above Max (ErrOverflow).
func Parse(s string) (Amount, error) {
	whole, frac, hasDot := cut(s, '.')
	if hasDot && frac == "" {
		return 0, fmt.Errorf("parse %q: %w", s, ErrSyntax)
	}
	w, err := parseDigits(whole)
	if err != nil {
		return 0, fmt.Errorf("parse %q: %w", s, err)
	}
	var f uint64
	if hasDot {
		if err := checkDigits(frac); err != nil {
			return 0, fmt.Errorf("parse %q: %w", s, err)
		}
		if len(frac) > Decimals {
			return 0, fmt.Errorf("parse %q: %w", s, ErrTooPrecise)
		}
		f, _ = parseDigits(frac) // at most 6 checked digits: cannot fail
		for i := len(frac); i < Decimals; i++ {
			f *= 10
		}
	}
	if w > uint64(Max)/uint64(USDC) {
		return 0, fmt.Errorf("parse %q: %w", s, ErrOverflow)
	}
	v := w*uint64(USDC) + f
	if v > uint64(Max) {
		return 0, fmt.Errorf("parse %q: %w", s, ErrOverflow)
	}
	return Amount(v), nil
}

// ParseUnits parses a non-negative decimal integer count of atomic units such as "50000".
// It rejects empty input, signs, spaces, dots and values above Max (ErrOverflow).
func ParseUnits(s string) (Amount, error) {
	v, err := parseDigits(s)
	if err != nil {
		return 0, fmt.Errorf("parse units %q: %w", s, err)
	}
	if v > uint64(Max) {
		return 0, fmt.Errorf("parse units %q: %w", s, ErrOverflow)
	}
	return Amount(v), nil
}

// cut splits s around the first sep.
func cut(s string, sep byte) (before, after string, found bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

// checkDigits reports ErrSyntax unless s is one or more ASCII digits.
func checkDigits(s string) error {
	if s == "" {
		return ErrSyntax
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return ErrSyntax
		}
	}
	return nil
}

// parseDigits parses one or more ASCII digits into a uint64. Unlike strconv it accepts nothing
// else: no sign, no underscores, no base prefix.
func parseDigits(s string) (uint64, error) {
	if err := checkDigits(s); err != nil {
		return 0, err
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

// MarshalJSON writes the amount as a JSON string of atomic units, e.g. "50000" (D-08).
// Negative amounts (signed ledger postings) are written with a leading "-".
func (a Amount) MarshalJSON() ([]byte, error) {
	return []byte(`"` + a.String() + `"`), nil
}

// UnmarshalJSON accepts only a JSON string holding a non-negative count of atomic units (D-08).
// JSON numbers, null and decimal USDC strings such as "0.05" are rejected, so the wire has exactly
// one representation.
func (a *Amount) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '"' {
		return fmt.Errorf("money: amount must be a JSON string of atomic units, got %s: %w", b, ErrSyntax)
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("money: decode amount: %w", err)
	}
	v, err := ParseUnits(s)
	if err != nil {
		return err
	}
	*a = v
	return nil
}
