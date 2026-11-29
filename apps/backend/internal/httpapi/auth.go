package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
)

// AgentStatus is an agent's lifecycle state (D-20).
type AgentStatus string

// Agent statuses. A paused agent still authenticates; its purchases are denied by
// policy with reason agent_paused (D-22, api-design.md §1.2).
const (
	AgentActive AgentStatus = "active"
	AgentPaused AgentStatus = "paused"
)

// AgentPrincipal is the authenticated agent behind a request.
type AgentPrincipal struct {
	AgentID string // UUIDv7 string
	Name    string
	Status  AgentStatus
}

// ErrUnknownAgentKey is what an AgentKeyLookup returns when no live key has the hash
// (never issued, or revoked by a rotation). Any other error is treated as internal.
var ErrUnknownAgentKey = errors.New("unknown agent key")

// AgentKeyLookup finds the agent owning an API key by the key's SHA-256 (D-20). The
// lookup is by hash, so the database never sees or stores the key itself.
type AgentKeyLookup interface {
	LookupByKeyHash(ctx context.Context, keyHash [32]byte) (AgentPrincipal, error)
}

// maxBearerLen bounds the credential we hash; real keys and tokens are far shorter.
const maxBearerLen = 512

// principalKey is the gin.Context key holding the AgentPrincipal.
const principalKey = "agentpay.principal"

// Authenticator holds both credentials of the API (D-20): agent keys, looked up by
// hash, and the single admin token from config. Each middleware knows the other kind so
// a valid credential on the wrong route gets 403 rather than 401 (api-design.md §1.2).
type Authenticator struct {
	lookup    AgentKeyLookup
	adminHash [32]byte
	hasAdmin  bool
}

// NewAuthenticator panics on a nil lookup (a wiring bug). A zero admin token disables
// the admin API: every admin request is then 401.
func NewAuthenticator(lookup AgentKeyLookup, adminToken config.Secret) *Authenticator {
	if lookup == nil {
		panic("httpapi.NewAuthenticator: nil AgentKeyLookup")
	}
	a := &Authenticator{lookup: lookup, hasAdmin: !adminToken.IsZero()}
	if a.hasAdmin {
		a.adminHash = sha256.Sum256(adminToken.Reveal())
	}
	return a
}

// AgentAuth authenticates /v1 agent routes with `Authorization: Bearer <agent key>`.
// Missing, malformed or unknown keys are 401; the admin token is 403. On success the
// principal is on the context (PrincipalFrom). The key is never logged.
func (a *Authenticator) AgentAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := BearerToken(c.GetHeader("Authorization"))
		if !ok {
			Abort(c, NewError(CodeUnauthenticated, "missing or malformed bearer credential"))
			return
		}
		if a.isAdmin(token) {
			Abort(c, NewError(CodeForbidden, "the admin token cannot call agent routes"))
			return
		}
		p, err := a.lookup.LookupByKeyHash(c.Request.Context(), sha256.Sum256([]byte(token)))
		switch {
		case errors.Is(err, ErrUnknownAgentKey):
			Abort(c, NewError(CodeUnauthenticated, "unknown or revoked agent key"))
			return
		case err != nil:
			Abort(c, Internal(err)) // err comes from the store and never contains the key
			return
		}
		c.Set(principalKey, p)
		c.Next()
	}
}

// AdminAuth authenticates /v1/admin routes with the admin token, compared in constant
// time. A valid agent key is 403; anything else is 401.
func (a *Authenticator) AdminAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := BearerToken(c.GetHeader("Authorization"))
		if !ok {
			Abort(c, NewError(CodeUnauthenticated, "missing or malformed bearer credential"))
			return
		}
		if a.isAdmin(token) {
			c.Next()
			return
		}
		_, err := a.lookup.LookupByKeyHash(c.Request.Context(), sha256.Sum256([]byte(token)))
		switch {
		case err == nil:
			Abort(c, NewError(CodeForbidden, "agent keys cannot call admin routes"))
		case errors.Is(err, ErrUnknownAgentKey):
			Abort(c, NewError(CodeUnauthenticated, "invalid admin token"))
		default:
			Abort(c, Internal(err))
		}
	}
}

// isAdmin compares token with the admin token in constant time. Both sides are hashed
// first so the comparison length is fixed and leaks nothing about the token's length.
func (a *Authenticator) isAdmin(token string) bool {
	h := sha256.Sum256([]byte(token))
	eq := subtle.ConstantTimeCompare(h[:], a.adminHash[:]) == 1
	return a.hasAdmin && eq
}

// PrincipalFrom returns the agent set by AgentAuth; ok is false on unauthenticated routes.
func PrincipalFrom(c *gin.Context) (AgentPrincipal, bool) {
	v, ok := c.Get(principalKey)
	if !ok {
		return AgentPrincipal{}, false
	}
	p, ok := v.(AgentPrincipal)
	return p, ok
}

// BearerToken extracts the credential from an Authorization header value: the scheme
// is case-insensitive (RFC 9110), the token must be non-empty, at most 512 bytes and
// contain no whitespace or control characters. Pure.
func BearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || token == "" || len(token) > maxBearerLen {
		return "", false
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= ' ' || token[i] > '~' {
			return "", false
		}
	}
	return token, true
}
