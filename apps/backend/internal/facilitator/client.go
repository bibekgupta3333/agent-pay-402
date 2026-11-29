package facilitator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/x402"
)

// Per-call deadlines. Settle gets the longest: the facilitator waits for the receipt on Base
// Sepolia, and the seller's settle budget is 20 s (x402-protocol.md §6).
const (
	DefaultVerifyTimeout    = 10 * time.Second
	DefaultSettleTimeout    = 20 * time.Second
	DefaultSupportedTimeout = 5 * time.Second
)

// MaxResponseBytes caps a facilitator response body. The live x402.org /supported answer, the
// largest one, is about 2 KiB; anything near this cap is not a facilitator talking.
const MaxResponseBytes = 64 << 10

// HTTPClientOptions configures NewHTTPClient. Zero values take the defaults.
type HTTPClientOptions struct {
	// HTTP is the client used for every call. Its redirect policy is replaced: a facilitator
	// answer is never a redirect. Default: dial and TLS handshake capped at 5 s.
	HTTP             *http.Client
	VerifyTimeout    time.Duration
	SettleTimeout    time.Duration
	SupportedTimeout time.Duration
	// Logger gets one debug line per call. Default: discard.
	Logger *slog.Logger
}

// HTTPClient talks to a facilitator over HTTP (x402-protocol.md §5). It implements Facilitator.
type HTTPClient struct {
	base             string
	http             *http.Client
	verifyTimeout    time.Duration
	settleTimeout    time.Duration
	supportedTimeout time.Duration
	log              *slog.Logger
}

// NewHTTPClient returns a client for the facilitator at baseURL, e.g. "https://x402.org/facilitator".
func NewHTTPClient(baseURL string, opts HTTPClientOptions) (*HTTPClient, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("facilitator: base URL %q: want http(s)://host[/path]", baseURL)
	}
	hc := defaultHTTP()
	if opts.HTTP != nil {
		c := *opts.HTTP
		hc = &c
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &HTTPClient{
		base:             strings.TrimRight(baseURL, "/"),
		http:             hc,
		verifyTimeout:    orDefault(opts.VerifyTimeout, DefaultVerifyTimeout),
		settleTimeout:    orDefault(opts.SettleTimeout, DefaultSettleTimeout),
		supportedTimeout: orDefault(opts.SupportedTimeout, DefaultSupportedTimeout),
		log:              opts.Logger,
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	return c, nil
}

func defaultHTTP() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = 5 * time.Second
	t.MaxIdleConnsPerHost = 4
	return &http.Client{Transport: t}
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// verifyWire is VerifyResult with isValid required.
type verifyWire struct {
	IsValid        *bool                      `json:"isValid"`
	InvalidReason  string                     `json:"invalidReason"`
	InvalidMessage string                     `json:"invalidMessage"`
	Payer          string                     `json:"payer"`
	Extensions     map[string]json.RawMessage `json:"extensions"`
}

// Verify calls POST /verify. A rejection (isValid false, also on HTTP 4xx) is a value.
func (c *HTTPClient) Verify(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (VerifyResult, error) {
	res, err := c.verify(ctx, p, r)
	c.logCall(ctx, "verify", p, err, slog.Bool("is_valid", res.IsValid), slog.String("reason", res.InvalidReason))
	return res, err
}

func (c *HTTPClient) verify(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (VerifyResult, error) {
	ex, err := c.post(ctx, "/verify", p, r, c.verifyTimeout)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("verify: %w", err)
	}
	if err := ex.statusUsable(); err != nil {
		return VerifyResult{}, fmt.Errorf("verify: %w", err)
	}
	var w verifyWire
	if err := x402.DecodeJSON(ex.body, &w); err != nil {
		return VerifyResult{}, fmt.Errorf("verify: %w: HTTP %d: %w", ErrBadResponse, ex.status, err)
	}
	res := VerifyResult{InvalidReason: w.InvalidReason, InvalidMessage: w.InvalidMessage, Payer: w.Payer, Extensions: w.Extensions}
	switch {
	case w.IsValid == nil:
		return VerifyResult{}, fmt.Errorf("verify: %w: HTTP %d: isValid missing", ErrBadResponse, ex.status)
	case *w.IsValid && !ex.ok():
		return VerifyResult{}, fmt.Errorf("verify: %w: isValid true with HTTP %d", ErrBadResponse, ex.status)
	case *w.IsValid && !samePayer(w.Payer, p):
		return VerifyResult{}, fmt.Errorf("verify: %w: payer %.64q is not the authorization's from", ErrBadResponse, w.Payer)
	}
	res.IsValid = *w.IsValid
	return res, nil
}

// Supported calls GET /supported.
func (c *HTTPClient) Supported(ctx context.Context) (SupportedResult, error) {
	res, err := c.supported(ctx)
	c.log.LogAttrs(ctx, slog.LevelDebug, "facilitator call", slog.String("op", "supported"),
		slog.Int("kinds", len(res.Kinds)), errAttr(err))
	return res, err
}

func (c *HTTPClient) supported(ctx context.Context) (SupportedResult, error) {
	ex, err := c.do(ctx, http.MethodGet, "/supported", nil, c.supportedTimeout)
	if err != nil {
		return SupportedResult{}, fmt.Errorf("supported: %w", err)
	}
	if err := ex.statusUsable(); err != nil {
		return SupportedResult{}, fmt.Errorf("supported: %w", err)
	}
	if !ex.ok() {
		return SupportedResult{}, fmt.Errorf("supported: %w: HTTP %d", ErrBadResponse, ex.status)
	}
	var res SupportedResult
	if err := x402.DecodeJSON(ex.body, &res); err != nil {
		return SupportedResult{}, fmt.Errorf("supported: %w: %w", ErrBadResponse, err)
	}
	if len(res.Kinds) == 0 {
		return SupportedResult{}, fmt.Errorf("supported: %w: no kinds", ErrBadResponse)
	}
	for i, k := range res.Kinds {
		if k.X402Version <= 0 || k.Scheme == "" || k.Network == "" {
			return SupportedResult{}, fmt.Errorf("supported: %w: kinds[%d] incomplete", ErrBadResponse, i)
		}
	}
	return res, nil
}

// exchange is one HTTP round trip as seen by the caller.
type exchange struct {
	status int
	body   []byte
}

func (e exchange) ok() bool { return e.status >= 200 && e.status < 300 }

// statusUsable accepts 2xx and 4xx (a facilitator reports rejections with 400) except 429.
func (e exchange) statusUsable() error {
	switch {
	case e.status >= 500 || e.status == http.StatusTooManyRequests:
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, e.status)
	case e.ok() || (e.status >= 400 && e.status < 500):
		return nil
	}
	return fmt.Errorf("%w: HTTP %d", ErrBadResponse, e.status)
}

func (c *HTTPClient) post(ctx context.Context, path string, p x402.PaymentPayload, r x402.PaymentRequirements, timeout time.Duration) (exchange, error) {
	body, err := json.Marshal(Request{X402Version: x402.Version, PaymentPayload: p, PaymentRequirements: r})
	if err != nil {
		return exchange{}, fmt.Errorf("encode request: %w", err)
	}
	return c.do(ctx, http.MethodPost, path, body, timeout)
}

// do runs one request under its own deadline. Its errors match ErrUnavailable (plus ErrTimeout)
// for transport failures and ErrBadResponse for an oversized or unreadable body; when the
// request may have reached the server they also match errMaybeSent.
func (c *HTTPClient) do(ctx context.Context, method, path string, body []byte, timeout time.Duration) (exchange, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var connected atomic.Bool
	// Once a connection is in hand the request bytes may be on the wire. Before that, nothing
	// was sent and the facilitator cannot have acted on it.
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return exchange{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return exchange{}, transportErr(err, connected.Load())
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return exchange{}, transportErr(err, true)
	}
	if len(raw) > MaxResponseBytes {
		return exchange{}, fmt.Errorf("%w: %w: body over %d bytes", errMaybeSent, ErrBadResponse, MaxResponseBytes)
	}
	return exchange{status: resp.StatusCode, body: raw}, nil
}

// errMaybeSent marks an error from a request that may have reached the facilitator. It stays
// inside the package: Settle turns it into ErrOutcomeUnknown.
var errMaybeSent = errors.New("request may have been received")

func transportErr(err error, maybeSent bool) error {
	kind := ErrUnavailable
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		err = fmt.Errorf("%w: %w", ErrTimeout, err)
	}
	if maybeSent {
		return fmt.Errorf("%w: %w: %w", errMaybeSent, kind, err)
	}
	return fmt.Errorf("%w: %w", kind, err)
}

// samePayer: a facilitator that names a payer must name the authorization's signer.
func samePayer(payer string, p x402.PaymentPayload) bool {
	return payer == "" || strings.EqualFold(payer, p.Payload.Authorization.From)
}

func (c *HTTPClient) logCall(ctx context.Context, op string, p x402.PaymentPayload, err error, attrs ...slog.Attr) {
	a := p.Payload.Authorization
	attrs = append(attrs, slog.String("op", op), slog.String("payer", a.From), slog.String("nonce", a.Nonce),
		slog.String("signature", SignaturePrefix(p.Payload.Signature)), errAttr(err))
	c.log.LogAttrs(ctx, slog.LevelDebug, "facilitator call", attrs...)
}

func errAttr(err error) slog.Attr {
	if err == nil {
		return slog.Attr{}
	}
	return slog.String("err", err.Error())
}

// SignaturePrefix shortens a signature for logs: a full signature is never logged.
func SignaturePrefix(sig string) string {
	const keep = 10 // "0x" + 8 hex digits: enough to tell two payments apart
	if len(sig) <= keep {
		return sig
	}
	return sig[:keep] + "…"
}
