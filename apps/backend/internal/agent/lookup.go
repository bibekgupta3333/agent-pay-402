package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
)

var _ httpapi.AgentKeyLookup = (*PostgresRepository)(nil)

// LookupByKeyHash finds the agent owning a live API key by the key's SHA-256 (D-20); the
// database never sees the key. An unknown or revoked key is httpapi.ErrUnknownAgentKey. A
// paused agent is still returned (it may authenticate and read; policy denies its purchases, D-22).
func (r *PostgresRepository) LookupByKeyHash(ctx context.Context, keyHash [32]byte) (httpapi.AgentPrincipal, error) {
	var p httpapi.AgentPrincipal
	var status string
	err := r.pool.QueryRow(ctx, `
SELECT a.id::text, a.name, a.status
FROM agent_api_keys k JOIN agents a ON a.id = k.agent_id
WHERE k.key_hash = $1 AND k.revoked_at IS NULL`, keyHash[:]).Scan(&p.AgentID, &p.Name, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpapi.AgentPrincipal{}, httpapi.ErrUnknownAgentKey
	}
	if err != nil {
		return httpapi.AgentPrincipal{}, fmt.Errorf("look up agent key: %w", err) // never includes the hash
	}
	p.Status = httpapi.AgentStatus(status)
	return p, nil
}
