// Package auth issues and verifies the ephemeral per-execution agent JWT
// (EdDSA, compact JWS). Tokens are never stored in Git or logs.
package auth

import (
	"crypto/ed25519"
	"errors"
	"time"
)

var (
	ErrNotImplemented    = errors.New("auth: not implemented")
	ErrMalformed         = errors.New("auth: malformed token")
	ErrUnsupportedAlg    = errors.New("auth: unsupported algorithm")
	ErrBadSignature      = errors.New("auth: invalid signature")
	ErrExpired           = errors.New("auth: token expired")
	ErrIssuer            = errors.New("auth: unexpected issuer")
	ErrAudience          = errors.New("auth: unexpected audience")
	ErrScope             = errors.New("auth: missing scope")
	ErrForbiddenScope    = errors.New("auth: scope not grantable to agents")
	ErrInvalidGrant      = errors.New("auth: grant is missing execution, agent, project or runner")
	ErrExecutionInactive = errors.New("auth: execution or lease not active")
)

// Scopes an agent may receive. Agents can read their context and publish
// authorized artifacts; they can never approve or change states.
const (
	ScopeContextRead   = "context:read"
	ScopeArtifactWrite = "artifact:write"
)

var AgentScopes = []string{ScopeContextRead, ScopeArtifactWrite}

type Claims struct {
	Sub       string   `json:"sub"` // "execution:{id}"
	AgentID   string   `json:"agent_id"`
	ProjectID string   `json:"project_id"`
	RunnerID  string   `json:"runner_id"`
	Scope     []string `json:"scope"`
	Aud       string   `json:"aud"`
	Iss       string   `json:"iss"`
	Iat       int64    `json:"iat"`
	Exp       int64    `json:"exp"`
	Jti       string   `json:"jti"`
}

// ExecutionID returns the id in Sub, or "" when Sub is not an execution.
func (c Claims) ExecutionID() string {
	return ""
}

type AgentGrant struct {
	ExecutionID string
	AgentID     string
	ProjectID   string
	RunnerID    string
	Scopes      []string
}

type Issuer struct {
	Key      ed25519.PrivateKey
	Issuer   string
	Audience string
	TTL      time.Duration
	Clock    func() time.Time
}

// Issue signs a token for one execution. Scopes outside AgentScopes are
// rejected with ErrForbiddenScope and incomplete grants with ErrInvalidGrant.
func (i *Issuer) Issue(g AgentGrant) (string, Claims, error) {
	return "", Claims{}, ErrNotImplemented
}

type Verifier struct {
	Key      ed25519.PublicKey
	Issuer   string
	Audience string
	Clock    func() time.Time
	// Active reports whether the execution and its lease are still active.
	Active func(executionID string) bool
}

// Verify checks algorithm, signature, issuer, audience, expiry, the required
// scope and that the execution is still active, in that order.
func (v *Verifier) Verify(token, requiredScope string) (Claims, error) {
	return Claims{}, ErrNotImplemented
}
