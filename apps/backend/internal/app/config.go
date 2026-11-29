package app

import (
	"log/slog"
	"strings"
)

// Config is the little configuration the mode skeleton needs. internal/config will
// replace LoadConfig; keep this the only place that reads these variables.
type Config struct {
	APIAddr     string
	GatewayAddr string
	LogLevel    string
}

// LoadConfig reads API_ADDR, GATEWAY_ADDR and LOG_LEVEL through lookup (os.LookupEnv in main).
func LoadConfig(lookup func(string) (string, bool)) Config {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && v != "" {
			return v
		}
		return def
	}
	return Config{
		APIAddr:     get("API_ADDR", ":8080"),
		GatewayAddr: get("GATEWAY_ADDR", ":8081"),
		LogLevel:    strings.ToLower(get("LOG_LEVEL", "info")),
	}
}

// Debug reports whether LOG_LEVEL=debug; it also switches Gin out of release mode.
func (c Config) Debug() bool { return c.LogLevel == "debug" }

// SlogLevel maps LOG_LEVEL to a slog level; unknown values mean info.
func (c Config) SlogLevel() slog.Level {
	switch c.LogLevel {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
