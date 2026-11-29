package config

import (
	"strings"
	"testing"
)

func TestRedactURLHidesWholeUserinfo(t *testing.T) {
	for _, raw := range []string{
		"nats://s3cr3t-token@localhost:4222",
		"redis://:pw@localhost:6379/0",
		"postgres://agentpay:pw@localhost:5432/agentpay",
		"postgres://h/db?password=s3cr3t-token&sslpassword=s3cr3t-token&pwd=s3cr3t-token",
		"nats:s3cr3t-token@localhost:4222",
		"nats://s3cr3t/token@localhost",
		"redis://localhost:6379/0#s3cr3t-token",
	} {
		got := RedactURL(raw)
		for _, leak := range []string{"s3cr3t", "pw@", "agentpay:"} {
			if strings.Contains(got, leak) {
				t.Errorf("RedactURL(%q) = %q leaks %q", raw, got, leak)
			}
		}
	}
}
