package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

var testKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, MasterKeySize))

// env returns a lookup over a minimal valid environment with overrides applied.
// An override value of "<unset>" removes the key.
func env(overrides map[string]string) LookupFunc {
	m := map[string]string{ //nolint:gosec // G101: fake local-dev credentials in a test fixture
		"DATABASE_URL":         "postgres://agentpay:agentpay@localhost:15432/agentpay?sslmode=disable",
		"AGENTPAY_MASTER_KEY":  testKey,
		"AGENTPAY_ADMIN_TOKEN": "admin-secret",
	}
	for k, v := range overrides {
		if v == "<unset>" {
			delete(m, k)
			continue
		}
		m[k] = v
	}
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestConfigDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	checks := []struct{ name, got, want string }{
		{"RedisURL", c.RedisURL, DefaultRedisURL},
		{"NATSURL", c.NATSURL, DefaultNATSURL},
		{"APIAddr", c.APIAddr, ":8080"},
		{"GatewayAddr", c.GatewayAddr, ":8081"},
		{"GatewayInternalURL", c.GatewayInternalURL, DefaultGatewayInternalURL},
		{"GatewayPublicURL", c.GatewayPublicURL, "http://localhost:8081"},
		{"Network", c.Network, "eip155:84532"},
		{"Facilitator", string(c.Facilitator), "mock"},
	}
	for _, ch := range checks {
		if ch.got != ch.want {
			t.Errorf("%s = %q, want %q", ch.name, ch.got, ch.want)
		}
	}
	if c.RateLimitRate != 5 || c.RateLimitBurst != 20 {
		t.Errorf("rate limits = %d/%d, want 5/20", c.RateLimitRate, c.RateLimitBurst)
	}
	if c.DemoMode {
		t.Error("DemoMode defaults to true, want false")
	}
	if c.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", c.LogLevel)
	}
	if c.MasterKey.Len() != MasterKeySize || !bytes.Equal(c.MasterKey.Reveal(), bytes.Repeat([]byte{7}, MasterKeySize)) {
		t.Errorf("MasterKey not decoded (len %d)", c.MasterKey.Len())
	}
	if string(c.AdminToken.Reveal()) != "admin-secret" {
		t.Error("AdminToken.Reveal does not return the value")
	}
}

func TestConfigOverrides(t *testing.T) {
	c, err := Load(env(map[string]string{
		"FACILITATOR": "mock", "DEMO_MODE": "true", "LOG_LEVEL": "debug", "API_ADDR": ":9000",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Facilitator != FacilitatorMock || !c.DemoMode || c.LogLevel != slog.LevelDebug || c.APIAddr != ":9000" {
		t.Fatalf("overrides not applied: %+v", c)
	}
}

func TestConfigRejectsDemoWithPublicFacilitator(t *testing.T) {
	_, err := Load(env(map[string]string{"FACILITATOR": "public", "DEMO_MODE": "true"}))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "DEMO_MODE requires FACILITATOR=mock") {
		t.Fatalf("public demo config returned %v", err)
	}
}

func TestConfigRejectsMainnet(t *testing.T) {
	for _, network := range []string{"eip155:8453", "eip155:1", "base", "EIP155:84532"} {
		_, err := Load(env(map[string]string{"NETWORK": network}))
		if !errors.Is(err, ErrNetworkNotOK) {
			t.Errorf("NETWORK=%q: err = %v, want ErrNetworkNotOK", network, err)
		}
	}
}

func TestConfigRequiresMasterKey(t *testing.T) {
	cases := map[string]struct {
		value string
		want  error
	}{
		"unset":      {"<unset>", ErrMissing},
		"empty":      {"", ErrMissing},
		"not base64": {"not-base64!!", ErrInvalid},
		"too short":  {base64.StdEncoding.EncodeToString([]byte("short")), ErrInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(env(map[string]string{"AGENTPAY_MASTER_KEY": tc.value}))
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), "AGENTPAY_MASTER_KEY") {
				t.Fatalf("err = %v, want %v naming AGENTPAY_MASTER_KEY", err, tc.want)
			}
		})
	}
}

func TestConfigRequiresDatabaseURLAndAdminToken(t *testing.T) {
	for _, key := range []string{"DATABASE_URL", "AGENTPAY_ADMIN_TOKEN"} {
		_, err := Load(env(map[string]string{key: "<unset>"}))
		if !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), key) {
			t.Errorf("%s unset: err = %v", key, err)
		}
	}
}

func TestConfigRejectsBadValues(t *testing.T) {
	for key, val := range map[string]string{"FACILITATOR": "cdp", "DEMO_MODE": "maybe", "LOG_LEVEL": "loud"} {
		_, err := Load(env(map[string]string{key: val}))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%q: err = %v", key, val, err)
		}
	}
}

func TestConfigGatewayPublicURL(t *testing.T) {
	c, err := Load(env(map[string]string{"GATEWAY_PUBLIC_URL": "https://gw.example.test/"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.GatewayPublicURL != "https://gw.example.test" {
		t.Errorf("trailing slash kept: %q", c.GatewayPublicURL)
	}
	for _, bad := range []string{"localhost:8081", "ftp://gw", "http://", "http://u:p@gw", "http://gw?x=1", "http://gw#f"} {
		_, err := Load(env(map[string]string{"GATEWAY_PUBLIC_URL": bad}))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "GATEWAY_PUBLIC_URL") {
			t.Errorf("GATEWAY_PUBLIC_URL=%q: err = %v", bad, err)
		}
	}
}

func TestConfigGatewayInternalURL(t *testing.T) {
	c, err := Load(env(map[string]string{"GATEWAY_INTERNAL_URL": "http://gateway:8081/"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.GatewayInternalURL != "http://gateway:8081" {
		t.Errorf("trailing slash kept: %q", c.GatewayInternalURL)
	}
	for _, bad := range []string{"localhost:8081", "ftp://gw", "http://", "http://u:p@gw", "http://gw?x=1", "http://gw#f"} {
		_, err := Load(env(map[string]string{"GATEWAY_INTERNAL_URL": bad}))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "GATEWAY_INTERNAL_URL") {
			t.Errorf("GATEWAY_INTERNAL_URL=%q: err = %v", bad, err)
		}
	}
}

func TestConfigReportsParseAndValidateErrorsTogether(t *testing.T) {
	_, err := Load(env(map[string]string{"DEMO_MODE": "maybe", "NETWORK": "eip155:8453", "AGENTPAY_MASTER_KEY": "!!"}))
	if !errors.Is(err, ErrInvalid) || !errors.Is(err, ErrNetworkNotOK) {
		t.Fatalf("err = %v, want both the parse and the validate error", err)
	}
	if errors.Is(err, ErrMissing) {
		t.Fatalf("bad master key also reported as missing: %v", err)
	}
}

func TestConfigNeverPrintsSecrets(t *testing.T) {
	c, err := Load(env(map[string]string{ //nolint:gosec // G101: fake passwords; the test asserts they never print
		"DATABASE_URL": "postgres://agentpay:pgpass-xyz@db:5432/agentpay?sslmode=disable",
		"REDIS_URL":    "redis://user:redispass-xyz@redis:6379/0",
		"NATS_URL":     "nats://nats:natspass-xyz@nats:4222",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "cfg", c, "key", c.MasterKey)
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("config", "cfg", c, "token", c.AdminToken)
	outputs := map[string]string{
		"fmt":        fmt.Sprintf("%v %+v %#v %s", c, c, c, c),
		"fmt fields": fmt.Sprintf("%v %+v %#v %s %x %q", c.MasterKey, c.AdminToken, c.MasterKey, c.AdminToken, c.MasterKey, c.AdminToken),
		"pointer":    fmt.Sprintf("%v %+v", &c, &c),
		"slog":       buf.String(),
	}
	secrets := []string{"admin-secret", testKey, string(bytes.Repeat([]byte{7}, MasterKeySize)), "070707",
		"pgpass-xyz", "redispass-xyz", "natspass-xyz"}
	for name, out := range outputs {
		for _, secret := range secrets {
			if strings.Contains(out, secret) {
				t.Errorf("%s output leaks %q: %s", name, secret, out)
			}
		}
	}
	if !strings.Contains(outputs["fmt"], "postgres://xxxxx@db:5432") {
		t.Errorf("DatabaseURL not shown redacted: %s", outputs["fmt"])
	}
}

func TestRedactURL(t *testing.T) {
	cases := map[string]string{ //nolint:gosec // G101: fake userinfo; the test asserts it is redacted
		"":                          "",
		"redis://localhost:16379/0": "redis://localhost:16379/0",
		"postgres://u:p@h/db":       "postgres://xxxxx@h/db",
		"host=db user=u password=p": redacted,
		"://bad":                    redacted,
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestConfigFacilitatorURLDefaults: each facilitator gets its own default URL, and an explicit
// FACILITATOR_URL wins.
func TestConfigFacilitatorURLDefaults(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"mock default", nil, "http://mockfacilitator:9002"},
		{"public default", map[string]string{"FACILITATOR": "public"}, "https://x402.org/facilitator"},
		{"mock override", map[string]string{"FACILITATOR_URL": "http://localhost:19002"}, "http://localhost:19002"},
		{"public override", map[string]string{"FACILITATOR": "public", "FACILITATOR_URL": "https://facilitator.example/x402"},
			"https://facilitator.example/x402"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(env(tc.env))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if c.FacilitatorURL != tc.want {
				t.Errorf("FacilitatorURL = %q, want %q", c.FacilitatorURL, tc.want)
			}
		})
	}
}

// TestConfigRejectsBadFacilitatorURL: public is https only; the mock may be plain http, but every
// URL must be a plain http(s) base without credentials.
func TestConfigRejectsBadFacilitatorURL(t *testing.T) {
	tests := []struct{ facilitator, url string }{
		{"public", "http://x402.org/facilitator"},
		{"public", "x402.org/facilitator"},
		{"mock", "ftp://mockfacilitator:9002"},
		{"mock", "mockfacilitator:9002"},
		{"mock", "http://"},
		{"mock", "http://user:pass@mockfacilitator:9002"},
		{"mock", "http://mockfacilitator:9002/?x=1"},
	}
	for _, tc := range tests {
		_, err := Load(env(map[string]string{"FACILITATOR": tc.facilitator, "FACILITATOR_URL": tc.url}))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "FACILITATOR_URL") {
			t.Errorf("%s %q: err = %v", tc.facilitator, tc.url, err)
		}
		if err != nil && strings.Contains(err.Error(), "pass") {
			t.Errorf("error leaks URL credentials: %v", err)
		}
	}
}

func TestConfigRateLimits(t *testing.T) {
	c, err := Load(env(map[string]string{"RATE_LIMIT_RATE": "7", "RATE_LIMIT_BURST": "100"}))
	if err != nil || c.RateLimitRate != 7 || c.RateLimitBurst != 100 {
		t.Fatalf("Load rate limits = %d/%d, %v, want 7/100", c.RateLimitRate, c.RateLimitBurst, err)
	}
	for _, name := range []string{"RATE_LIMIT_RATE", "RATE_LIMIT_BURST"} {
		for _, value := range []string{"0", "-1", "1.2", "4294967296"} {
			_, err := Load(env(map[string]string{name: value}))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%s: %v, want ErrInvalid naming the variable", name, value, err)
			}
		}
	}
}

func TestChainRPCURL(t *testing.T) {
	const override = "https://provider.example/private-rpc-token?key=private-query-key"
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"mock", nil, DefaultMockFacilitatorURL + "/rpc"},
		{"mock override", map[string]string{"FACILITATOR_URL": "http://localhost:1234/facilitator/"}, "http://localhost:1234/facilitator/rpc"},
		{"public", map[string]string{"FACILITATOR": "public"}, DefaultBaseSepoliaRPCURL},
		{"explicit RPC", map[string]string{"CHAIN_RPC_URL": override}, override},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(env(tc.env))
			if err != nil || cfg.ChainRPCURL != tc.want {
				t.Fatalf("wrong chain RPC configuration: %v", err)
			}
			if view := fmt.Sprintf("%#v %v %v", cfg, cfg, cfg.LogValue()); strings.Contains(view, "private-") {
				t.Fatal("chain RPC credentials leaked in config output")
			}
		})
	}
	_, err := Load(env(map[string]string{"CHAIN_RPC_URL": "wss://provider.example/private-rpc-token"}))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "CHAIN_RPC_URL") || strings.Contains(err.Error(), "private-") {
		t.Fatalf("invalid chain RPC configuration: %v", err)
	}
}
