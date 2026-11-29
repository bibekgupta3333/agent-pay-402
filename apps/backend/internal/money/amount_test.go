package money

import (
	"encoding/json"
	"errors"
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
		{"9223372036854775807", Max, nil},
		{"9223372036854775808", 0, ErrOverflow},
		{"18446744073709551616", 0, ErrOverflow},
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
		{Max, `{"amount":"9223372036854775807"}`},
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
	for _, a := range []Amount{0, 1, 50_000, USDC, Max} {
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
		`"-50000"`,              // negative inbound
		`"+50000"`,              // sign
		`""`,                    // empty
		`" 50000"`,              // space
		`"9223372036854775808"`, // overflow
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
		if err != nil {
			if a != 0 {
				t.Fatalf("Parse(%q) returned %d with error %v", s, a, err)
			}
			return
		}
		if a.IsNegative() {
			t.Fatalf("Parse(%q) = %d, negative", s, a)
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
		u, err := ParseUnits(a.String())
		if err != nil || u != a {
			t.Fatalf("ParseUnits(String(%d)) = %d, %v", a, u, err)
		}
	})
}
