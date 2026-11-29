package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

var testKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, MasterKeySize))

// env returns a lookup over a minimal valid environment with overrides applied.
// An override value of "<unset>" removes the key.
func env(overrides map[string]string) LookupFunc {
	m := map[string]string{
		"DATABASE_URL":         "postgres://agentpay:agentpay@localhost:55432/agentpay?sslmode=disable",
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
		{"Network", c.Network, "eip155:84532"},
		{"Facilitator", string(c.Facilitator), "mock"},
	}
	for _, ch := range checks {
		if ch.got != ch.want {
			t.Errorf("%s = %q, want %q", ch.name, ch.got, ch.want)
		}
	}
	if c.DemoMode {
		t.Error("DemoMode defaults to true, want false")
	}
	if c.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", c.LogLevel)
	}
	if len(c.MasterKey) != MasterKeySize {
		t.Errorf("MasterKey len = %d", len(c.MasterKey))
	}
}

func TestConfigOverrides(t *testing.T) {
	c, err := Load(env(map[string]string{
		"FACILITATOR": "public", "DEMO_MODE": "true", "LOG_LEVEL": "debug", "API_ADDR": ":9000",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Facilitator != FacilitatorPublic || !c.DemoMode || c.LogLevel != slog.LevelDebug || c.APIAddr != ":9000" {
		t.Fatalf("overrides not applied: %+v", c)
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

func TestConfigLogValueHidesSecrets(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "cfg", c)
	out := buf.String()
	for _, secret := range []string{"admin-secret", testKey, "agentpay:agentpay"} {
		if strings.Contains(out, secret) {
			t.Fatalf("log output leaks %q: %s", secret, out)
		}
	}
}
