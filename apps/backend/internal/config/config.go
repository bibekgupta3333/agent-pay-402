package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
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
	DefaultRedisURL    = "redis://localhost:56379/0"
	DefaultNATSURL     = "nats://localhost:54222"
	DefaultAPIAddr     = ":8080"
	DefaultGatewayAddr = ":8081"
)

// Sentinel errors returned (wrapped) by Load and Validate.
var (
	ErrMissing      = errors.New("required variable is not set")
	ErrInvalid      = errors.New("invalid value")
	ErrNetworkNotOK = errors.New("network not allowed (D-06: only " + NetworkBaseSepolia + ")")
)

// LookupFunc reads one variable. os.LookupEnv satisfies it; tests pass a map lookup.
type LookupFunc func(key string) (string, bool)

// Config is the typed process configuration. Build it with Load.
type Config struct {
	DatabaseURL string
	RedisURL    string
	NATSURL     string
	MasterKey   []byte // decoded AGENTPAY_MASTER_KEY, MasterKeySize bytes
	AdminToken  string
	APIAddr     string
	GatewayAddr string
	Network     string
	Facilitator Facilitator
	DemoMode    bool
	LogLevel    slog.Level
}

// Load reads every variable through lookup, applies defaults and validates the result.
// An empty value counts as unset.
func Load(lookup LookupFunc) (Config, error) {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return def
	}

	c := Config{
		DatabaseURL: get("DATABASE_URL", ""),
		RedisURL:    get("REDIS_URL", DefaultRedisURL),
		NATSURL:     get("NATS_URL", DefaultNATSURL),
		AdminToken:  get("AGENTPAY_ADMIN_TOKEN", ""),
		APIAddr:     get("API_ADDR", DefaultAPIAddr),
		GatewayAddr: get("GATEWAY_ADDR", DefaultGatewayAddr),
		Network:     get("NETWORK", NetworkBaseSepolia),
		Facilitator: Facilitator(get("FACILITATOR", string(FacilitatorMock))),
	}

	var errs []error
	if raw := get("AGENTPAY_MASTER_KEY", ""); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("AGENTPAY_MASTER_KEY: not base64: %w", ErrInvalid))
		case len(key) != MasterKeySize:
			errs = append(errs, fmt.Errorf("AGENTPAY_MASTER_KEY: %d bytes, want %d: %w", len(key), MasterKeySize, ErrInvalid))
		default:
			c.MasterKey = key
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
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Validate checks required values and allowed choices. All problems are reported together.
func (c Config) Validate() error {
	var errs []error
	if c.DatabaseURL == "" {
		errs = append(errs, fmt.Errorf("DATABASE_URL: %w", ErrMissing))
	}
	if c.MasterKey == nil {
		errs = append(errs, fmt.Errorf("AGENTPAY_MASTER_KEY: %w", ErrMissing))
	} else if len(c.MasterKey) != MasterKeySize {
		errs = append(errs, fmt.Errorf("AGENTPAY_MASTER_KEY: %d bytes, want %d: %w", len(c.MasterKey), MasterKeySize, ErrInvalid))
	}
	if c.AdminToken == "" {
		errs = append(errs, fmt.Errorf("AGENTPAY_ADMIN_TOKEN: %w", ErrMissing))
	}
	// D-06: no mainnet config path. Anything but Base Sepolia is refused.
	if c.Network != NetworkBaseSepolia {
		errs = append(errs, fmt.Errorf("NETWORK %q: %w", c.Network, ErrNetworkNotOK))
	}
	if c.Facilitator != FacilitatorMock && c.Facilitator != FacilitatorPublic {
		errs = append(errs, fmt.Errorf("FACILITATOR %q (want mock or public): %w", c.Facilitator, ErrInvalid))
	}
	return errors.Join(errs...)
}

// LogValue keeps secrets (master key, admin token, database password) out of logs.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("redis_url", c.RedisURL),
		slog.String("nats_url", c.NATSURL),
		slog.String("api_addr", c.APIAddr),
		slog.String("gateway_addr", c.GatewayAddr),
		slog.String("network", c.Network),
		slog.String("facilitator", string(c.Facilitator)),
		slog.Bool("demo_mode", c.DemoMode),
		slog.String("log_level", c.LogLevel.String()),
	)
}
