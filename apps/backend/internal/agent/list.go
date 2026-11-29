package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
)

// Page sizes for the admin list (api-design.md §1.6).
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// ErrInvalidCursor means a ?cursor= value we did not issue.
var ErrInvalidCursor = errors.New("invalid cursor")

// Cursor is the (created_at, id) of the last row of a page; the next page starts after it.
type Cursor struct {
	CreatedAt time.Time
	ID        string
}

// cursorJSON is the opaque cursor's content before base64.
type cursorJSON struct {
	T  string `json:"t"`
	ID string `json:"id"`
}

// EncodeCursor makes the opaque ?cursor= value. Pure.
func EncodeCursor(c Cursor) string {
	b, _ := json.Marshal(cursorJSON{T: c.CreatedAt.UTC().Format(time.RFC3339Nano), ID: c.ID}) // strings only: cannot fail
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor reverses EncodeCursor; anything else is ErrInvalidCursor. Pure.
func DecodeCursor(s string) (Cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) > 256 {
		return Cursor{}, ErrInvalidCursor
	}
	var cj cursorJSON
	if err := json.Unmarshal(b, &cj); err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	t, err := time.Parse(time.RFC3339Nano, cj.T)
	if err != nil || !ids.Valid(cj.ID) {
		return Cursor{}, ErrInvalidCursor
	}
	return Cursor{CreatedAt: t.UTC(), ID: cj.ID}, nil
}

// ListQuery selects one page of agents, newest first. Zero Status and NamePrefix mean no filter.
type ListQuery struct {
	Status     Status
	NamePrefix string
	Limit      int     // 1..MaxLimit
	After      *Cursor // nil for the first page
}

// Page is one page of agents; Next is nil on the last page.
type Page struct {
	Agents []Agent
	Next   *Cursor
}

// List returns one page of agents ordered by (created_at, id) descending (api-design.md §1.6).
func (r *PostgresRepository) List(ctx context.Context, q ListQuery) (Page, error) {
	if q.Limit < 1 || q.Limit > MaxLimit {
		return Page{}, fmt.Errorf("list agents: limit %d out of range", q.Limit)
	}
	var status, prefix, afterID *string
	var afterT *time.Time
	if q.Status != "" {
		s := string(q.Status)
		status = &s
	}
	if q.NamePrefix != "" {
		prefix = &q.NamePrefix
	}
	if q.After != nil {
		afterT, afterID = &q.After.CreatedAt, &q.After.ID
	}
	// left(name, length(prefix)) = prefix is a literal prefix match: no LIKE wildcards to escape.
	rows, err := r.pool.Query(ctx, selectAgent+`
WHERE ($1::text IS NULL OR a.status = $1)
  AND ($2::text IS NULL OR left(a.name, length($2)) = $2)
  AND ($3::timestamptz IS NULL OR (a.created_at, a.id) < ($3, $4::uuid))
ORDER BY a.created_at DESC, a.id DESC
LIMIT $5`, status, prefix, afterT, afterID, q.Limit+1)
	if err != nil {
		return Page{}, fmt.Errorf("list agents: %w", err)
	}
	agents, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Agent, error) { return scanAgent(row) })
	if err != nil {
		return Page{}, fmt.Errorf("list agents: %w", err)
	}
	page := Page{Agents: agents}
	if len(agents) > q.Limit { // one extra row was read only to know a next page exists
		page.Agents = agents[:q.Limit]
		last := page.Agents[q.Limit-1]
		page.Next = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// SetStatus pauses or resumes an agent and bumps its version. ifMatch, when set, must equal
// the current version (ErrVersionConflict otherwise). Setting the status the agent already has
// changes nothing, version included. An unknown agent is ErrNotFound.
func (r *PostgresRepository) SetStatus(ctx context.Context, id string, s Status, ifMatch *int, now time.Time) (Agent, error) {
	if !ids.Valid(id) {
		return Agent{}, ErrNotFound
	}
	if _, err := ParseStatus(string(s)); err != nil {
		return Agent{}, err
	}
	a, err := scanAgent(r.pool.QueryRow(ctx, `
WITH a AS (
  UPDATE agents SET status = $2, version = version + 1, updated_at = $3
  WHERE id = $1 AND ($4::int IS NULL OR version = $4) AND status <> $2
  RETURNING *
)
SELECT a.id::text, a.name, a.status, a.version, COALESCE(w.address, ''), a.created_at, a.updated_at
FROM a LEFT JOIN wallets w ON w.agent_id = a.id`, id, string(s), now, ifMatch))
	if errors.Is(err, pgx.ErrNoRows) {
		// Nothing updated: no such agent, a stale If-Match, or already in that status (a no-op).
		cur, gerr := r.Get(ctx, id)
		switch {
		case gerr != nil:
			return Agent{}, gerr
		case ifMatch != nil && cur.Version != *ifMatch:
			return Agent{}, ErrVersionConflict
		case cur.Status == s:
			return cur, nil
		default: // the row changed between the UPDATE and the read
			return Agent{}, ErrVersionConflict
		}
	}
	if err != nil {
		return Agent{}, fmt.Errorf("set agent status: %w", err)
	}
	return a, nil
}
