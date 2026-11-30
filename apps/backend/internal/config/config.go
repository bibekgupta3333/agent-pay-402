package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
)

// NetworkBaseSepolia is the only network AgentPay runs on (D-06: testnet only, no mainnet path).
const NetworkBaseSepolia = "eip155:84532"

// MasterKeySize is the length in bytes of the decoded AGENTPAY_MASTER_KEY.
const MasterKeySize = 32

// Facilitator selects the x402 facilitator adapter.
type Facilitator string

// Supported facilitators.
const (
	FacilitatorMock   Facilitator = "mock"
	FacilitatorPublic Facilitator = "public"
)

// Defaults for optional variables. The ports match the docker compose stack.
const (
	DefaultRedisURL    = "redis://localhost:16379/0"
	DefaultNATSURL     = "nats://localhost:14222"
	DefaultAPIAddr     = ":8080"
	DefaultGatewayAddr = ":8081"
	DefaultWorkerAddr  = ":8082"
	// DefaultGatewayInternalURL is how agentpayd reaches its gateway process.
	DefaultGatewayInternalURL = "http://localhost:8081"
	// DefaultGatewayPublicURL is how agents reach the gateway locally; each service's
	// gateway_url is built under it.
	DefaultGatewayPublicURL = "http://localhost:8081"
	// DefaultMockFacilitatorURL is cmd/mockfacilitator in the compose stack and the Helm chart.
	DefaultMockFacilitatorURL = "http://mockfacilitator:9002"
	// DefaultPublicFacilitatorURL is the public testnet facilitator; its /supported lists v2
	// exact on eip155:84532 (validated live, docs/x402-protocol.md §5).
	DefaultPublicFacilitatorURL = "https://x402.org/facilitator"
	DefaultBaseSepoliaRPCURL    = "https://sepolia.base.org"
)

// Sentinel errors returned (wrapped) by Load and Validate.
var (
	ErrMissing      = errors.New("required variable is not set")
	ErrInvalid      = errors.New("invalid value")
	ErrNetworkNotOK = errors.New("network not allowed (D-06: only " + NetworkBaseSepolia + ")")
)

// DefaultRateLimitRate and DefaultRateLimitBurst apply per agent (D-42).
const (
	DefaultRateLimitRate  uint32 = 5
	DefaultRateLimitBurst uint32 = 20
)

const masterKeyVar = "AGENTPAY_MASTER_KEY"

// LookupFunc reads one variable. os.LookupEnv satisfies it; tests pass a map lookup.
type LookupFunc func(key string) (string, bool)

// Config is the typed process configuration. Build it with Load.
// Printing or logging a Config never shows secrets or URL passwords.
type Config struct {
	DatabaseURL    string
	RedisURL       string
	RateLimitRate  uint32 // tokens per second
	RateLimitBurst uint32
	NATSURL        string
	MasterKey      Secret // decoded AGENTPAY_MASTER_KEY, MasterKeySize bytes
	AdminToken     Secret
	APIAddr        string
	GatewayAddr    string
	WorkerAddr     string
	// GatewayInternalURL is the base URL used by the purchase processor inside the stack.
	GatewayInternalURL string
	// GatewayPublicURL is the gateway's base URL as agents reach it (GATEWAY_PUBLIC_URL).
	GatewayPublicURL string
	Network          string
	Facilitator      Facilitator
	// FacilitatorURL is the facilitator base URL (FACILITATOR_URL). The default depends on
	// Facilitator; public must be https, mock may be any http(s) URL.
	FacilitatorURL string
	// ChainRPCURL is the read-only RPC endpoint. It may contain a provider credential.
	ChainRPCURL string `json:"-"`
	DemoMode    bool
	LogLevel    slog.Level
}

// Load reads every variable through lookup, applies defaults and validates the result.
// An empty value counts as unset. Parse and validation errors are reported together.
func Load(lookup LookupFunc) (Config, error) {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return def
	}

	c := Config{
		DatabaseURL:        get("DATABASE_URL", ""),
		RedisURL:           get("REDIS_URL", DefaultRedisURL),
		NATSURL:            get("NATS_URL", DefaultNATSURL),
		AdminToken:         NewSecret([]byte(get("AGENTPAY_ADMIN_TOKEN", ""))),
		APIAddr:            get("API_ADDR", DefaultAPIAddr),
		GatewayAddr:        get("GATEWAY_ADDR", DefaultGatewayAddr),
		WorkerAddr:         get("WORKER_ADDR", DefaultWorkerAddr),
		GatewayInternalURL: strings.TrimRight(get("GATEWAY_INTERNAL_URL", DefaultGatewayInternalURL), "/"),
		GatewayPublicURL:   strings.TrimRight(get("GATEWAY_PUBLIC_URL", DefaultGatewayPublicURL), "/"),
		Network:            get("NETWORK", NetworkBaseSepolia),
		Facilitator:        Facilitator(get("FACILITATOR", string(FacilitatorMock))),
	}

	def := DefaultMockFacilitatorURL
	if c.Facilitator == FacilitatorPublic {
		def = DefaultPublicFacilitatorURL
	}
	c.FacilitatorURL = get("FACILITATOR_URL", def)
	rpcURL := strings.TrimRight(c.FacilitatorURL, "/") + "/rpc"
	if c.Facilitator == FacilitatorPublic {
		rpcURL = DefaultBaseSepoliaRPCURL
	}
	c.ChainRPCURL = get("CHAIN_RPC_URL", rpcURL)

	var errs []error
	readLimit := func(name string, fallback uint32) uint32 {
		value, err := strconv.ParseUint(get(name, strconv.FormatUint(uint64(fallback), 10)), 10, 32)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: want a positive 32-bit integer: %w", name, ErrInvalid))
			return fallback
		}
		return uint32(value)
	}
	c.RateLimitRate = readLimit("RATE_LIMIT_RATE", DefaultRateLimitRate)
	c.RateLimitBurst = readLimit("RATE_LIMIT_BURST", DefaultRateLimitBurst)
	skip := map[string]bool{}
	if raw := get(masterKeyVar, ""); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			// Never echo the raw value: it is the secret.
			errs = append(errs, fmt.Errorf("%s: not base64: %w", masterKeyVar, ErrInvalid))
			skip[masterKeyVar] = true // already reported; don't also say "missing"
		} else {
			c.MasterKey = NewSecret(key)
		}
	}
	demo, err := strconv.ParseBool(get("DEMO_MODE", "false"))
	if err != nil {
		errs = append(errs, fmt.Errorf("DEMO_MODE: %w", ErrInvalid))
	}
	c.DemoMode = demo
	if err := c.LogLevel.UnmarshalText([]byte(get("LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", ErrInvalid))
	}

	errs = append(errs, c.validate(skip)...)
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return c, nil
}

// Validate checks required values and allowed choices. All problems are reported together.
func (c Config) Validate() error { return errors.Join(c.validate(nil)...) }

func (c Config) validate(skip map[string]bool) []error {
	var errs []error
	if c.RateLimitRate == 0 {
		errs = append(errs, fmt.Errorf("RATE_LIMIT_RATE: want a positive integer: %w", ErrInvalid))
	}
	if c.RateLimitBurst == 0 {
		errs = append(errs, fmt.Errorf("RATE_LIMIT_BURST: want a positive integer: %w", ErrInvalid))
	}
	if c.DatabaseURL == "" {
		errs = append(errs, fmt.Errorf("DATABASE_URL: %w", ErrMissing))
	}
	switch {
	case skip[masterKeyVar]:
	case c.MasterKey.IsZero():
		errs = append(errs, fmt.Errorf("%s: %w", masterKeyVar, ErrMissing))
	case c.MasterKey.Len() != MasterKeySize:
		errs = append(errs, fmt.Errorf("%s: %d bytes, want %d: %w", masterKeyVar, c.MasterKey.Len(), MasterKeySize, ErrInvalid))
	}
	if c.AdminToken.IsZero() {
		errs = append(errs, fmt.Errorf("AGENTPAY_ADMIN_TOKEN: %w", ErrMissing))
	}
	// D-06: no mainnet config path. Anything but Base Sepolia is refused.
	if c.Network != NetworkBaseSepolia {
		errs = append(errs, fmt.Errorf("NETWORK %q: %w", c.Network, ErrNetworkNotOK))
	}
	if !isBaseURL(c.GatewayPublicURL) {
		// The value is not echoed: a malformed URL could carry credentials.
		errs = append(errs, fmt.Errorf("GATEWAY_PUBLIC_URL: want an http(s) base URL without credentials, query or fragment: %w", ErrInvalid))
	}
	if !isBaseURL(c.GatewayInternalURL) {
		errs = append(errs, fmt.Errorf("GATEWAY_INTERNAL_URL: want an http(s) base URL without credentials, query or fragment: %w", ErrInvalid))
	}
	if c.Facilitator != FacilitatorMock && c.Facilitator != FacilitatorPublic {
		errs = append(errs, fmt.Errorf("FACILITATOR %q (want mock or public): %w", c.Facilitator, ErrInvalid))
	}
	if c.DemoMode && c.Facilitator != FacilitatorMock {
		errs = append(errs, fmt.Errorf("DEMO_MODE requires FACILITATOR=mock: %w", ErrInvalid))
	}
	if err := checkFacilitatorURL(c.Facilitator, c.FacilitatorURL); err != nil {
		errs = append(errs, err)
	}
	if c.ChainRPCURL != "" {
		u, err := url.Parse(c.ChainRPCURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Fragment != "" {
			errs = append(errs, fmt.Errorf("CHAIN_RPC_URL: want an absolute http(s) URL without a fragment: %w", ErrInvalid))
		}
	}
	return errs
}

// isBaseURL reports whether s is an absolute http(s) URL with a host and no credentials,
// query or fragment, so a path can be appended to it. Pure.
func isBaseURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// checkFacilitatorURL: the public facilitator is reached over https only (it settles real testnet
// transfers); the mock runs inside the stack and may use plain http.
func checkFacilitatorURL(f Facilitator, raw string) error {
	if !isBaseURL(raw) {
		return fmt.Errorf("FACILITATOR_URL %q (want http(s)://host[/path]): %w", RedactURL(raw), ErrInvalid)
	}
	if f == FacilitatorPublic && !strings.HasPrefix(raw, "https://") {
		return fmt.Errorf("FACILITATOR_URL %q: public facilitator needs https: %w", RedactURL(raw), ErrInvalid)
	}
	return nil
}

// redactedView is what every printing path shows: secrets masked, URL passwords removed.
func (c Config) redactedView() string {
	return fmt.Sprintf("Config{DatabaseURL:%s RedisURL:%s NATSURL:%s MasterKey:%s AdminToken:%s "+
		"APIAddr:%s GatewayAddr:%s WorkerAddr:%s GatewayPublicURL:%s GatewayInternalURL:%s Network:%s Facilitator:%s FacilitatorURL:%s DemoMode:%t LogLevel:%s}",
		RedactURL(c.DatabaseURL), RedactURL(c.RedisURL), RedactURL(c.NATSURL), redacted, redacted,
		c.APIAddr, c.GatewayAddr, c.WorkerAddr, c.GatewayPublicURL, c.GatewayInternalURL, c.Network, c.Facilitator, RedactURL(c.FacilitatorURL), c.DemoMode, c.LogLevel)
}

// String returns the redacted view (used by %v and %+v).
func (c Config) String() string { return c.redactedView() }

// GoString returns the redacted view (used by %#v).
func (c Config) GoString() string { return c.redactedView() }

// LogValue keeps secrets and URL passwords out of structured logs.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("database_url", RedactURL(c.DatabaseURL)),
		slog.String("redis_url", RedactURL(c.RedisURL)),
		slog.Uint64("rate_limit_rate", uint64(c.RateLimitRate)),
		slog.Uint64("rate_limit_burst", uint64(c.RateLimitBurst)),
		slog.String("nats_url", RedactURL(c.NATSURL)),
		slog.String("api_addr", c.APIAddr),
		slog.String("gateway_addr", c.GatewayAddr),
		slog.String("worker_addr", c.WorkerAddr),
		slog.String("gateway_public_url", c.GatewayPublicURL),
		slog.String("gateway_internal_url", c.GatewayInternalURL),
		slog.String("network", c.Network),
		slog.String("facilitator", string(c.Facilitator)),
		slog.String("facilitator_url", RedactURL(c.FacilitatorURL)),
		slog.Bool("demo_mode", c.DemoMode),
		slog.String("log_level", c.LogLevel.String()),
	)
}
