package money

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"strings"
	"testing"
)

func TestAmountArithmetic(t *testing.T) {
	tests := []struct {
		name    string
		op      func(a, b Amount) (Amount, error)
		a, b    Amount
		want    Amount
		wantErr error
	}{
		{"add small", Add, 50_000, 25_000, 75_000, nil},
		{"add zero", Add, 0, 0, 0, nil},
		{"add negative result", Add, 10, -30, -20, nil},
		{"add mixed signs at edges", Add, Max, Min, -1, nil},
		{"add up to max", Add, Max - 1, 1, Max, nil},
		{"add overflow at max", Add, Max, 1, 0, ErrOverflow},
		{"add overflow max+max", Add, Max, Max, 0, ErrOverflow},
		{"add down to min", Add, Min + 1, -1, Min, nil},
		{"add overflow at min", Add, Min, -1, 0, ErrOverflow},
		{"add overflow min+min", Add, Min, Min, 0, ErrOverflow},
		{"sub small", Sub, 75_000, 25_000, 50_000, nil},
		{"sub negative result", Sub, 25_000, 75_000, -50_000, nil},
		{"sub to zero", Sub, USDC, USDC, 0, nil},
		{"sub down to min", Sub, -1, Max, Min, nil},
		{"sub overflow at min", Sub, Min, 1, 0, ErrOverflow},
		{"sub overflow zero-min", Sub, 0, Min, 0, ErrOverflow},
		{"sub -1-min is max", Sub, -1, Min, Max, nil},
		{"sub overflow at max", Sub, Max, -1, 0, ErrOverflow},
		{"sub same sign never overflows", Sub, Min, Min, 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.op(tt.a, tt.b)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestAmountMethodsDelegate(t *testing.T) {
	if got, err := Amount(2).Add(3); err != nil || got != 5 {
		t.Fatalf("Add = %d, %v", got, err)
	}
	if got, err := Amount(2).Sub(3); err != nil || got != -1 {
		t.Fatalf("Sub = %d, %v", got, err)
	}
	if _, err := Max.Add(1); !errors.Is(err, ErrOverflow) {
		t.Fatalf("Max.Add(1) err = %v", err)
	}
}

func TestNeg(t *testing.T) {
	tests := []struct {
		a, want Amount
		wantErr error
	}{
		{0, 0, nil},
		{50_000, -50_000, nil},
		{-50_000, 50_000, nil},
		{Max, -Max, nil},
		{Min + 1, Max, nil},
		{Min, 0, ErrOverflow},
	}
	for _, tt := range tests {
		got, err := tt.a.Neg()
		if !errors.Is(err, tt.wantErr) || got != tt.want {
			t.Errorf("Neg(%d) = %d, %v; want %d, %v", tt.a, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestSum(t *testing.T) {
	tests := []struct {
		name    string
		in      []Amount
		want    Amount
		wantErr error
	}{
		{"empty", nil, 0, nil},
		{"one", []Amount{7}, 7, nil},
		{"balanced posting", []Amount{-50_000, 50_000}, 0, nil},
		{"many", []Amount{1, 2, 3, -10}, -4, nil},
		{"recovers below max", []Amount{Max, -1, 1}, Max, nil},
		{"overflow at max", []Amount{Max, 1, -1}, 0, ErrOverflow},
		{"overflow at min", []Amount{Min, -1}, 0, ErrOverflow},
	}
	for _, tt := range tests {
		got, err := Sum(tt.in...)
		if !errors.Is(err, tt.wantErr) || got != tt.want {
			t.Errorf("%s: Sum = %d, %v; want %d, %v", tt.name, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestParsePositive(t *testing.T) {
	tests := []struct {
		in      string
		parse   func(string) (Amount, error)
		want    Amount
		wantErr error
	}{
		{"0.05", ParsePositive, 50_000, nil},
		{"0.000001", ParsePositive, 1, nil},
		{"0", ParsePositive, 0, ErrNotPositive},
		{"0.000000", ParsePositive, 0, ErrNotPositive},
		{"-1", ParsePositive, 0, ErrSyntax},
		{"50000", ParseUnitsPositive, 50_000, nil},
		{"0", ParseUnitsPositive, 0, ErrNotPositive},
		{"-1", ParseUnitsPositive, 0, ErrSyntax},
		{"00", ParseUnitsPositive, 0, ErrSyntax},
	}
	for _, tt := range tests {
		got, err := tt.parse(tt.in)
		if !errors.Is(err, tt.wantErr) || got != tt.want {
			t.Errorf("parse(%q) = %d, %v; want %d, %v", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestErrorEchoTruncated(t *testing.T) {
	in := strings.Repeat("x", 1000)
	_, err := Parse(in)
	if !errors.Is(err, ErrSyntax) {
		t.Fatalf("err = %v", err)
	}
	if msg := err.Error(); len(msg) > 100 || !strings.HasPrefix(msg, "money: ") {
		t.Fatalf("error not truncated or unprefixed (%d bytes): %s", len(msg), msg)
	}
}

func TestAmountComparisons(t *testing.T) {
	tests := []struct {
		a, b Amount
		cmp  int
	}{
		{0, 0, 0}, {1, 2, -1}, {2, 1, 1}, {-5, 5, -1}, {Min, Max, -1}, {Max, Min, 1},
	}
	for _, tt := range tests {
		if got := tt.a.Cmp(tt.b); got != tt.cmp {
			t.Errorf("%d.Cmp(%d) = %d, want %d", tt.a, tt.b, got, tt.cmp)
		}
		if got := tt.a.Less(tt.b); got != (tt.cmp < 0) {
			t.Errorf("%d.Less(%d) = %v", tt.a, tt.b, got)
		}
	}
	preds := []struct {
		a                   Amount
		zero, neg, positive bool
	}{
		{0, true, false, false}, {1, false, false, true}, {-1, false, true, false}, {Min, false, true, false},
	}
	for _, p := range preds {
		if p.a.IsZero() != p.zero || p.a.IsNegative() != p.neg || p.a.IsPositive() != p.positive {
			t.Errorf("%d: IsZero=%v IsNegative=%v IsPositive=%v", p.a, p.a.IsZero(), p.a.IsNegative(), p.a.IsPositive())
		}
	}
}

func TestStringAndFormat(t *testing.T) {
	tests := []struct {
		a      Amount
		str    string
		format string
	}{
		{0, "0", "0.000000"},
		{1, "1", "0.000001"},
		{50_000, "50000", "0.050000"},
		{USDC, "1000000", "1.000000"},
		{1_250_000, "1250000", "1.250000"},
		{-50_000, "-50000", "-0.050000"},
		{Max, "9223372036854775807", "9223372036854.775807"},
		{Min, "-9223372036854775808", "-9223372036854.775808"},
	}
	for _, tt := range tests {
		if got := tt.a.String(); got != tt.str {
			t.Errorf("String(%d) = %q, want %q", int64(tt.a), got, tt.str)
		}
		if got := tt.a.Format(); got != tt.format {
			t.Errorf("Format(%d) = %q, want %q", int64(tt.a), got, tt.format)
		}
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		in      string
		want    Amount
		wantErr error
	}{
		{"0.05", 50_000, nil},
		{"0", 0, nil},
		{"0.000000", 0, nil},
		{"1", USDC, nil},
		{"12.5", 12_500_000, nil},
		{"0.000001", 1, nil},
		{"007.10", 7_100_000, nil},
		{"9223372036854.775807", Max, nil},
		{"9223372036854.775808", 0, ErrOverflow},
		{"9223372036855", 0, ErrOverflow},
		{"99999999999999999999999", 0, ErrOverflow},
		{"0.0000001", 0, ErrTooPrecise},
		{"1.1234567", 0, ErrTooPrecise},
		{"0.0000000000000000000000001", 0, ErrTooPrecise},
		{"", 0, ErrSyntax},
		{".", 0, ErrSyntax},
		{".5", 0, ErrSyntax},
		{"5.", 0, ErrSyntax},
		{"-1", 0, ErrSyntax},
		{"+1", 0, ErrSyntax},
		{"-0.05", 0, ErrSyntax},
		{" 1", 0, ErrSyntax},
		{"1 ", 0, ErrSyntax},
		{"1 000", 0, ErrSyntax},
		{"1e6", 0, ErrSyntax},
		{"1E6", 0, ErrSyntax},
		{"1.5e2", 0, ErrSyntax},
		{"1,5", 0, ErrSyntax},
		{"1.2.3", 0, ErrSyntax},
		{"1_000", 0, ErrSyntax},
		{"0x10", 0, ErrSyntax},
		{"NaN", 0, ErrSyntax},
		{"Inf", 0, ErrSyntax},
		{"1.00000x0", 0, ErrSyntax},
		{"١", 0, ErrSyntax}, // non-ASCII digit
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := Parse(tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Parse(%q) err = %v, want %v", tt.in, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("Parse(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestParseUnits(t *testing.T) {
	tests := []struct {
		in      string
		want    Amount
		wantErr error
	}{
		{"50000", 50_000, nil},
		{"0", 0, nil},
		{"999999999999999999", 999_999_999_999_999_999, nil}, // 18 digits: the canonical maximum
		{"1000000000000000000", 0, ErrOverflow},              // 19 digits
		{"9223372036854775807", 0, ErrOverflow},              // 19 digits, even though it fits int64
		{"18446744073709551616", 0, ErrOverflow},
		{"050000", 0, ErrSyntax}, // zero-padded
		{"00", 0, ErrSyntax},
		{"-0", 0, ErrSyntax},
		{"0000000000000000000001", 0, ErrSyntax},
		{"", 0, ErrSyntax},
		{"-50000", 0, ErrSyntax},
		{"+50000", 0, ErrSyntax},
		{"0.05", 0, ErrSyntax},
		{" 5", 0, ErrSyntax},
		{"5e4", 0, ErrSyntax},
		{"5_000", 0, ErrSyntax},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseUnits(tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ParseUnits(%q) err = %v, want %v", tt.in, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("ParseUnits(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestParseFormatRoundTrip(t *testing.T) {
	for _, a := range []Amount{0, 1, 999_999, USDC, 50_000, 1_250_000, 123_456_789, Max} {
		s := a.Format()
		got, err := Parse(s)
		if err != nil {
			t.Fatalf("Parse(Format(%d)=%q): %v", a, s, err)
		}
		if got != a {
			t.Fatalf("round trip %d -> %q -> %d", a, s, got)
		}
		if a > 999_999_999_999_999_999 {
			continue // beyond the 18-digit canonical units form
		}
		u, err := ParseUnits(a.String())
		if err != nil || u != a {
			t.Fatalf("ParseUnits(String(%d)) = %d, %v", a, u, err)
		}
	}
	// Canonical form: Format of a parsed value always has six decimals.
	for in, want := range map[string]string{"0.05": "0.050000", "1": "1.000000", "007.1": "7.100000"} {
		a, err := Parse(in)
		if err != nil {
			t.Fatalf("Parse(%q): %v", in, err)
		}
		if got := a.Format(); got != want {
			t.Fatalf("Format(Parse(%q)) = %q, want %q", in, got, want)
		}
	}
}

func TestJSONMarshalRejectsBeyondWireRange(t *testing.T) {
	for _, a := range []Amount{Max, Min, 1_000_000_000_000_000_000, -1_000_000_000_000_000_000} {
		if _, err := json.Marshal(a); !errors.Is(err, ErrOverflow) {
			t.Errorf("Marshal(%d) err = %v, want ErrOverflow", int64(a), err)
		}
	}
}

func TestJSONMarshal(t *testing.T) {
	type body struct {
		Amount Amount `json:"amount"`
	}
	tests := []struct {
		a    Amount
		want string
	}{
		{50_000, `{"amount":"50000"}`},
		{0, `{"amount":"0"}`},
		{-50_000, `{"amount":"-50000"}`},
		{999_999_999_999_999_999, `{"amount":"999999999999999999"}`},
		{-999_999_999_999_999_999, `{"amount":"-999999999999999999"}`},
	}
	for _, tt := range tests {
		b, err := json.Marshal(body{tt.a})
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != tt.want {
			t.Errorf("Marshal(%d) = %s, want %s", tt.a, b, tt.want)
		}
	}
}

func TestJSONRoundTrip(t *testing.T) {
	type body struct {
		Amount Amount `json:"amount"`
	}
	for _, a := range []Amount{0, 1, 50_000, USDC, -50_000, -1, 999_999_999_999_999_999, -999_999_999_999_999_999} {
		b, err := json.Marshal(body{a})
		if err != nil {
			t.Fatal(err)
		}
		var got body
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("Unmarshal(%s): %v", b, err)
		}
		if got.Amount != a {
			t.Fatalf("round trip %d -> %s -> %d", a, b, got.Amount)
		}
	}
}

func TestJSONUnmarshalRejects(t *testing.T) {
	for _, in := range []string{
		`50000`,                 // number, not string
		`5e4`,                   // number with exponent
		`null`,                  // null
		`true`,                  // bool
		`"0.05"`,                // decimal USDC is not the wire form
		`"+50000"`,              // plus sign
		`"-0"`,                  // negative zero
		`"--5"`,                 // double sign
		`"-"`,                   // bare sign
		`"00"`,                  // leading zero
		`"050000"`,              // zero-padded
		`"-050000"`,             // zero-padded negative
		`"1000000000000000000"`, // 19 digits
		`"9223372036854775807"`, // 19 digits, even though it fits int64
		`""`,                    // empty
		`" 50000"`,              // space
		`"\u0035"`,              // escape: would not re-marshal to the same bytes
		`"50000`,                // malformed string
		`{"amount":"50000"}`,    // object
	} {
		var a Amount
		if err := json.Unmarshal([]byte(in), &a); err == nil {
			t.Errorf("Unmarshal(%s) = %d, want error", in, a)
		}
	}
	// Errors from field decoding surface through encoding/json with the sentinel intact.
	var v struct {
		Amount Amount `json:"amount"`
	}
	err := json.Unmarshal([]byte(`{"amount":"9223372036854775808"}`), &v)
	if !errors.Is(err, ErrOverflow) {
		t.Fatalf("err = %v, want ErrOverflow", err)
	}
	err = json.Unmarshal([]byte(`{"amount":"-0"}`), &v)
	if !errors.Is(err, ErrSyntax) {
		t.Fatalf("err = %v, want ErrSyntax", err)
	}
	err = json.Unmarshal([]byte(`{"amount":"-1000000000000000000"}`), &v)
	if !errors.Is(err, ErrOverflow) {
		t.Fatalf("err = %v, want ErrOverflow", err)
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"0", "0.05", "1", "1.000001", "0.000001", "12.5", "007.10",
		"9223372036854.775807", "9223372036854.775808", "0.0000001",
		"", ".", ".5", "5.", "-1", "+1", " 1", "1e6", "1.2.3", "1_000", "NaN", "١",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a, err := Parse(s)
		want, ok := parseOracle(s)
		if !ok {
			if err == nil {
				t.Fatalf("Parse(%q) = %d, oracle rejects it", s, a)
			}
			if a != 0 {
				t.Fatalf("Parse(%q) returned %d with error %v", s, a, err)
			}
			if !errors.Is(err, ErrSyntax) && !errors.Is(err, ErrTooPrecise) && !errors.Is(err, ErrOverflow) {
				t.Fatalf("Parse(%q) err = %v, not a package sentinel", s, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("Parse(%q) err = %v, oracle accepts it as %d", s, err, want)
		}
		if a != want {
			t.Fatalf("Parse(%q) = %d, oracle says %d", s, a, want)
		}
		formatted := a.Format()
		b, err := Parse(formatted)
		if err != nil {
			t.Fatalf("Parse(Format(Parse(%q))) = Parse(%q): %v", s, formatted, err)
		}
		if a != b {
			t.Fatalf("round trip %q -> %d -> %q -> %d", s, a, formatted, b)
		}
		if formatted != b.Format() {
			t.Fatalf("Format not canonical: %q vs %q", formatted, b.Format())
		}
	})
}

// decimalUSDC is the oracle's grammar for Parse, written independently of the implementation.
var decimalUSDC = regexp.MustCompile(`^([0-9]+)(?:\.([0-9]{1,6}))?$`)

// parseOracle computes Parse's expected result with math/big: ok is false whenever Parse must fail.
func parseOracle(s string) (Amount, bool) {
	m := decimalUSDC.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	whole, ok := new(big.Int).SetString(m[1], 10)
	if !ok {
		return 0, false
	}
	frac := big.NewInt(0)
	if m[2] != "" {
		frac.SetString(m[2]+strings.Repeat("0", 6-len(m[2])), 10)
	}
	v := whole.Mul(whole, big.NewInt(1_000_000))
	v.Add(v, frac)
	if !v.IsInt64() {
		return 0, false
	}
	return Amount(v.Int64()), true
}

func FuzzUnmarshalJSON(f *testing.F) {
	for _, s := range []string{
		`"0"`, `"50000"`, `"-50000"`, `"999999999999999999"`, `"-999999999999999999"`,
		`"1000000000000000000"`, `"-0"`, `"00"`, `"050000"`, `"+1"`, `"0.05"`, `""`, `"-"`,
		`"\u0035"`, `50000`, `null`, `"`, `"5`, `{}`, `[]`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		var a Amount
		if err := a.UnmarshalJSON(in); err != nil {
			return
		}
		out, err := a.MarshalJSON()
		if err != nil {
			t.Fatalf("MarshalJSON(%d): %v", a, err)
		}
		if !bytes.Equal(in, out) {
			t.Fatalf("UnmarshalJSON(%q) = %d re-marshals to %q", in, a, out)
		}
	})
}
