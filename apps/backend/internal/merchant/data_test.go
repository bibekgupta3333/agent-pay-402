package merchant

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseTicker(t *testing.T) {
	tests := []struct {
		raw, want string
		err       bool
	}{
		{"", DefaultTicker, false},
		{"aapl", "AAPL", false},
		{"BRK.B", "BRK.B", false},
		{"X1", "X1", false},
		{"ABCDEFGHIJ", "ABCDEFGHIJ", false},
		{"ABCDEFGHIJK", "", true},
		{"AA PL", "", true},
		{"AAPL;drop", "", true},
		{"ÄPL", "", true},
		{"../etc", "", true},
	}
	for _, tt := range tests {
		got, err := ParseTicker(tt.raw)
		if tt.err {
			if !errors.Is(err, ErrBadTicker) {
				t.Errorf("ParseTicker(%q) err = %v, want ErrBadTicker", tt.raw, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("ParseTicker(%q) = %q, %v; want %q", tt.raw, got, err, tt.want)
		}
	}
}

func TestDecimal(t *testing.T) {
	tests := map[int64]string{0: "0.00", 5: "0.05", 100: "1.00", 12345: "123.45", -7: "-0.07", -250: "-2.50"}
	for in, want := range tests {
		if got := decimal(in); got != want {
			t.Errorf("decimal(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestPickStaysInRange(t *testing.T) {
	for _, ticker := range []string{"A", "AAPL", "MSFT", "BRK.B", "ZZZZZZZZZZ"} {
		for _, r := range [][2]int64{{0, 0}, {-100, 100}, {1_000, 90_000}, {0, 5}} {
			if v := pick(ticker, "s", r[0], r[1]); v < r[0] || v > r[1] {
				t.Errorf("pick(%q, %v) = %d, out of range", ticker, r, v)
			}
		}
	}
}

func TestSentimentLabel(t *testing.T) {
	tests := map[int64]string{-100: "negative", -25: "negative", -24: "neutral", 0: "neutral", 24: "neutral", 25: "positive", 100: "positive"}
	for in, want := range tests {
		if got := SentimentLabel(in); got != want {
			t.Errorf("SentimentLabel(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestPayloadsAreDeterministicPerTicker(t *testing.T) {
	builders := map[string]func(string) any{
		"market":       func(s string) any { return NewMarketData(s) },
		"fundamentals": func(s string) any { return NewFundamentals(s) },
		"news":         func(s string) any { return NewNews(s) },
		"sentiment":    func(s string) any { return NewSentiment(s) },
		"report":       func(s string) any { return NewPremiumReport(s) },
	}
	for name, build := range builders {
		if !reflect.DeepEqual(build("AAPL"), build("AAPL")) {
			t.Errorf("%s: two calls for the same ticker differ", name)
		}
		if reflect.DeepEqual(build("AAPL"), build("MSFT")) {
			t.Errorf("%s: different tickers give the same payload", name)
		}
	}
}

func TestMarketDataIsConsistent(t *testing.T) {
	for _, ticker := range []string{"A", "AAPL", "MSFT", "NVDA", "BRK.B", "TSLA", "X"} {
		m := NewMarketData(ticker)
		hi, lo, op, cl := hundredths(t, m.High), hundredths(t, m.Low), hundredths(t, m.Open), hundredths(t, m.Close)
		if hi < max(op, cl) || lo > min(op, cl) || lo <= 0 {
			t.Errorf("%s: inconsistent bar %+v", ticker, m)
		}
	}
}

func TestPremiumReportRatingFollowsSentiment(t *testing.T) {
	for _, ticker := range []string{"AAPL", "MSFT", "NVDA", "TSLA", "AMZN", "GOOGL"} {
		r := NewPremiumReport(ticker)
		if r.Rating == "" || r.Rating != ratings[r.Sentiment.Label] {
			t.Errorf("%s: rating %q for sentiment %q", ticker, r.Rating, r.Sentiment.Label)
		}
		if !strings.Contains(r.RecentHeadline.Title, ticker) {
			t.Errorf("%s: headline %q does not name the ticker", ticker, r.RecentHeadline.Title)
		}
	}
}

func hundredths(t *testing.T, s string) int64 {
	t.Helper()
	whole, frac, ok := strings.Cut(s, ".")
	if !ok || len(frac) != 2 {
		t.Fatalf("bad decimal %q", s)
	}
	var n int64
	for _, c := range whole + frac {
		if c < '0' || c > '9' {
			t.Fatalf("bad decimal %q", s)
		}
		n = n*10 + int64(c-'0')
	}
	return n
}
