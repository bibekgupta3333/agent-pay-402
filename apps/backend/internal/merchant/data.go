package merchant

import (
	"errors"
	"fmt"
	"hash/fnv"
)

// DefaultTicker is used when a request carries no ticker.
const DefaultTicker = "ACME"

// maxTickerLen bounds a ticker like real exchange symbols (e.g. "GOOGL", "BRK.B").
const maxTickerLen = 10

// AsOf is the fixed date on every canned payload, so responses never depend on the clock.
const AsOf = "2026-11-27"

// ErrBadTicker is returned by ParseTicker for a malformed symbol.
var ErrBadTicker = errors.New("ticker must be 1-10 characters of A-Z, 0-9 or '.'")

// ParseTicker normalises a ticker: empty means DefaultTicker, lowercase is upcased,
// anything outside [A-Z0-9.] is refused. Pure.
func ParseTicker(raw string) (string, error) {
	if raw == "" {
		return DefaultTicker, nil
	}
	if len(raw) > maxTickerLen {
		return "", ErrBadTicker
	}
	b := []byte(raw)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z':
			b[i] = c - 'a' + 'A'
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.':
		default:
			return "", ErrBadTicker
		}
	}
	return string(b), nil
}

// seed derives a stable number from the ticker and a salt, so each field of each
// payload is deterministic but differs between tickers. Pure.
func seed(ticker, salt string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(ticker + "|" + salt)) // hash.Hash.Write never fails.
	return h.Sum64()
}

// pick returns a deterministic value in [lo, hi] (hi well below MaxInt64). Pure.
func pick(ticker, salt string, lo, hi int64) int64 {
	return lo + int64(seed(ticker, salt)%uint64(hi-lo+1)) //nolint:gosec // result < hi-lo+1, fits int64
}

// decimal formats an integer number of hundredths as "123.45". These prices are demo
// data, not money, but they still never touch floats (D-08). Pure.
func decimal(hundredths int64) string {
	sign := ""
	if hundredths < 0 {
		sign, hundredths = "-", -hundredths
	}
	return fmt.Sprintf("%s%d.%02d", sign, hundredths/100, hundredths%100)
}

// MarketData is the market-data payload: one daily OHLCV bar.
type MarketData struct {
	Ticker string `json:"ticker"`
	AsOf   string `json:"as_of"`
	Open   string `json:"open"`
	High   string `json:"high"`
	Low    string `json:"low"`
	Close  string `json:"close"`
	Volume int64  `json:"volume"`
}

// NewMarketData builds the canned bar for ticker. Pure.
func NewMarketData(ticker string) MarketData {
	closeP := pick(ticker, "close", 1_000, 90_000) // 10.00 .. 900.00
	spread := pick(ticker, "spread", 50, 900)
	openP := closeP - spread/2 + pick(ticker, "open", 0, spread)
	return MarketData{
		Ticker: ticker,
		AsOf:   AsOf,
		Open:   decimal(openP),
		High:   decimal(max(openP, closeP) + spread/3),
		Low:    decimal(min(openP, closeP) - spread/3),
		Close:  decimal(closeP),
		Volume: pick(ticker, "volume", 100_000, 90_000_000),
	}
}

// Fundamentals is the company-fundamentals payload: income statement and ratios.
type Fundamentals struct {
	Ticker            string `json:"ticker"`
	FiscalYear        int    `json:"fiscal_year"`
	Currency          string `json:"currency"`
	RevenueMillions   int64  `json:"revenue_millions"`
	NetIncomeMillions int64  `json:"net_income_millions"`
	EPS               string `json:"eps"`
	PERatio           string `json:"pe_ratio"`
	DebtToEquity      string `json:"debt_to_equity"`
}

// NewFundamentals builds the canned fundamentals for ticker. Pure.
func NewFundamentals(ticker string) Fundamentals {
	revenue := pick(ticker, "revenue", 500, 400_000)
	marginPct := pick(ticker, "margin", -5, 30)
	eps := pick(ticker, "eps", 10, 2_500)
	if marginPct < 0 {
		eps = -eps
	}
	return Fundamentals{
		Ticker:            ticker,
		FiscalYear:        2025,
		Currency:          "USD",
		RevenueMillions:   revenue,
		NetIncomeMillions: revenue * marginPct / 100,
		EPS:               decimal(eps),
		PERatio:           decimal(pick(ticker, "pe", 500, 6_000)),
		DebtToEquity:      decimal(pick(ticker, "de", 5, 300)),
	}
}

// Headline is one news item.
type Headline struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Source    string `json:"source"`
	Published string `json:"published"`
}

// News is the news-search payload.
type News struct {
	Ticker   string     `json:"ticker"`
	Articles []Headline `json:"articles"`
}

// newsCount is how many headlines a news search returns.
const newsCount = 3

var headlineTemplates = [...]string{
	"%s beats quarterly revenue estimates",
	"%s announces a new product line",
	"Analysts revise %s price target",
	"%s expands into new markets",
	"%s faces supply chain questions",
	"%s board approves share buyback",
}

var newsSources = [...]string{"Demo Wire", "Example Times", "Testnet Journal"}

// NewNews builds the canned headlines for ticker. Pure.
func NewNews(ticker string) News {
	n := News{Ticker: ticker, Articles: make([]Headline, 0, newsCount)}
	for i := range newsCount {
		salt := fmt.Sprintf("news%d", i)
		tpl := headlineTemplates[pick(ticker, salt, 0, int64(len(headlineTemplates)-1))]
		n.Articles = append(n.Articles, Headline{
			ID:        fmt.Sprintf("%s-%d", ticker, i+1),
			Title:     fmt.Sprintf(tpl, ticker),
			Source:    newsSources[pick(ticker, salt+"src", 0, int64(len(newsSources)-1))],
			Published: fmt.Sprintf("%sT%02d:00:00Z", AsOf, 8+3*i),
		})
	}
	return n
}

// Sentiment is the AI-sentiment payload: a score in [-1.00, 1.00] and a label.
type Sentiment struct {
	Ticker     string `json:"ticker"`
	Score      string `json:"score"`
	Label      string `json:"label"`
	Confidence string `json:"confidence"`
	Model      string `json:"model"`
}

// SentimentLabel maps a score in hundredths to a label. Pure.
func SentimentLabel(score int64) string {
	switch {
	case score >= 25:
		return "positive"
	case score <= -25:
		return "negative"
	default:
		return "neutral"
	}
}

// NewSentiment builds the canned sentiment for ticker. Pure.
func NewSentiment(ticker string) Sentiment {
	score := pick(ticker, "sentiment", -100, 100)
	return Sentiment{
		Ticker:     ticker,
		Score:      decimal(score),
		Label:      SentimentLabel(score),
		Confidence: decimal(pick(ticker, "confidence", 50, 99)),
		Model:      "demo-sentiment-v1",
	}
}

// PremiumReport is the premium-report payload: every other payload plus a rating.
type PremiumReport struct {
	Ticker         string       `json:"ticker"`
	Rating         string       `json:"rating"`
	Summary        string       `json:"summary"`
	MarketData     MarketData   `json:"market_data"`
	Fundamentals   Fundamentals `json:"fundamentals"`
	Sentiment      Sentiment    `json:"sentiment"`
	RecentHeadline Headline     `json:"recent_headline"`
}

// ratings maps a sentiment label to the report's rating.
var ratings = map[string]string{"positive": "buy", "neutral": "hold", "negative": "sell"}

// NewPremiumReport builds the canned report for ticker. Pure.
func NewPremiumReport(ticker string) PremiumReport {
	s := NewSentiment(ticker)
	rating := ratings[s.Label]
	return PremiumReport{
		Ticker: ticker,
		Rating: rating,
		Summary: fmt.Sprintf("Demo research view on %s: %s. Canned data, not investment advice.",
			ticker, rating),
		MarketData:     NewMarketData(ticker),
		Fundamentals:   NewFundamentals(ticker),
		Sentiment:      s,
		RecentHeadline: NewNews(ticker).Articles[0],
	}
}
