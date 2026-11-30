//go:build integration

package store

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

func TestPolicyMigrationBackfillsAndFollowsAgentCreation(t *testing.T) {
	ctx := t.Context()
	pool := freshDB(t)
	const policyMigration = "0013_policy.sql"
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	previous := fstest.MapFS{}
	for _, name := range names {
		if name >= policyMigration {
			continue
		}
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		previous[name] = &fstest.MapFile{Data: body}
	}
	if n, err := NewMigrator(pool, previous, nil).Migrate(ctx); err != nil || n != 12 {
		t.Fatalf("migrate through 0012: applied %d, err %v", n, err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO agents (name, status) VALUES ('old-active', 'active'), ('old-paused', 'paused')"); err != nil {
		t.Fatal(err)
	}
	body, err := migrations.FS.ReadFile(policyMigration)
	if err != nil {
		t.Fatal(err)
	}
	previous[policyMigration] = &fstest.MapFile{Data: body}
	if n, err := NewMigrator(pool, previous, nil).Migrate(ctx); err != nil || n != 1 {
		t.Fatalf("migrate 0013: applied %d, err %v", n, err)
	}
	if got := count(t, pool, "SELECT count(*) FROM policies WHERE rules = '{}'::jsonb AND version = 1"); got != 2 {
		t.Fatalf("backfilled %d default policies, want 2", got)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var agentID string
	if err := tx.QueryRow(ctx, "INSERT INTO agents (name) VALUES ('new-agent') RETURNING id::text").Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	var validDefault bool
	if err := tx.QueryRow(ctx, `SELECT rules = '{}'::jsonb AND version = 1 AND updated_at IS NOT NULL
		FROM policies WHERE agent_id = $1`, agentID).Scan(&validDefault); err != nil || !validDefault {
		t.Fatalf("new agent default policy in creation transaction = %t, err %v", validDefault, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := count(t, pool, "SELECT count(*) FROM policies"); got != 2 {
		t.Fatalf("policies after agent creation rolled back = %d, want 2", got)
	}
}
