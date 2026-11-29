package app

import (
	"context"
	"fmt"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

// SchemaCheck returns a readiness check that passes only when the database schema is
// at or above want, the latest migration this binary embeds (D-44: new code never
// takes traffic on an old schema). version reads the applied version, for example
// store.SchemaVersion over the pool.
func SchemaCheck(version func(ctx context.Context) (int, error), want int) httpapi.ReadinessCheck {
	return func(ctx context.Context) error {
		have, err := version(ctx)
		if err != nil {
			return fmt.Errorf("read schema version: %w", err)
		}
		return SchemaReady(have, want)
	}
}

// SchemaReady is the pure D-44 rule: ready when have >= want.
func SchemaReady(have, want int) error {
	if have < want {
		return fmt.Errorf("schema version %d is behind %d: run agentpayd migrate", have, want)
	}
	return nil
}
