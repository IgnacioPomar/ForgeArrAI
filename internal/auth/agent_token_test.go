package auth_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/auth"
)

const ttl = 15 * time.Minute

var t0 = time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)

type fixture struct {
	issuer   *auth.Issuer
	verifier *auth.Verifier
	now      time.Time
	active   map[string]bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	f := &fixture{now: t0, active: map[string]bool{"EX-183": true}}
	clock := func() time.Time { return f.now }
	f.issuer = &auth.Issuer{Key: priv, Issuer: "dor-server", Audience: "dor-agent-api", TTL: ttl, Clock: clock}
	f.verifier = &auth.Verifier{
		Key: pub, Issuer: "dor-server", Audience: "dor-agent-api", Clock: clock,
		Active: func(id string) bool { return f.active[id] },
	}
	return f
}

func grant() auth.AgentGrant {
	return auth.AgentGrant{
		ExecutionID: "EX-183",
		AgentID:     "feature-analyst",
		ProjectID:   "PROJECT-12",
		RunnerID:    "runner-1",
		Scopes:      []string{auth.ScopeContextRead, auth.ScopeArtifactWrite},
	}
}

func issue(t *testing.T, f *fixture) string {
	t.Helper()
	token, _, err := f.issuer.Issue(grant())
	require.NoError(t, err)
	return token
}

func b64(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestIssueAndVerifyRoundTrip(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	token, issued, err := f.issuer.Issue(grant())
	require.NoError(t, err)
	assert.Len(t, strings.Split(token, "."), 3, "compact JWS")

	claims, err := f.verifier.Verify(token, auth.ScopeContextRead)
	require.NoError(t, err)
	assert.Equal(t, issued, claims)
	assert.Equal(t, "execution:EX-183", claims.Sub)
	assert.Equal(t, "EX-183", claims.ExecutionID())
	assert.Equal(t, "feature-analyst", claims.AgentID)
	assert.Equal(t, "PROJECT-12", claims.ProjectID)
	assert.Equal(t, "runner-1", claims.RunnerID)
	assert.Equal(t, []string{auth.ScopeContextRead, auth.ScopeArtifactWrite}, claims.Scope)
	assert.Equal(t, "dor-server", claims.Iss)
	assert.Equal(t, "dor-agent-api", claims.Aud)
	assert.Equal(t, t0.Unix(), claims.Iat)
	assert.Equal(t, t0.Add(ttl).Unix(), claims.Exp)
	assert.NotEmpty(t, claims.Jti)
}

func TestHeaderUsesEdDSA(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	header, err := base64.RawURLEncoding.DecodeString(strings.Split(issue(t, f), ".")[0])
	require.NoError(t, err)
	assert.JSONEq(t, `{"alg":"EdDSA","typ":"JWT"}`, string(header))
}

func TestJTIIsUniquePerToken(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	seen := map[string]bool{}
	for range 100 {
		_, claims, err := f.issuer.Issue(grant())
		require.NoError(t, err)
		assert.False(t, seen[claims.Jti], "duplicate jti %s", claims.Jti)
		seen[claims.Jti] = true
	}
}

func TestIssueRejectsNonAgentScopes(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	for _, scope := range []string{"decision:write", "state:write", "admin"} {
		g := grant()
		g.Scopes = append(g.Scopes, scope)
		_, _, err := f.issuer.Issue(g)
		assert.ErrorIs(t, err, auth.ErrForbiddenScope, scope)
	}
}

func TestIssueRequiresCompleteGrant(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	for name, clear := range map[string]func(*auth.AgentGrant){
		"execution": func(g *auth.AgentGrant) { g.ExecutionID = "" },
		"agent":     func(g *auth.AgentGrant) { g.AgentID = "" },
		"project":   func(g *auth.AgentGrant) { g.ProjectID = "" },
		"runner":    func(g *auth.AgentGrant) { g.RunnerID = "" },
	} {
		g := grant()
		clear(&g)
		_, _, err := f.issuer.Issue(g)
		assert.ErrorIs(t, err, auth.ErrInvalidGrant, name)
	}
}

func TestVerifyRejectsTampering(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	parts := strings.Split(issue(t, f), ".")

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(payload, &claims))
	claims["scope"] = []string{"decision:write"}
	forgedPayload := parts[0] + "." + b64(claims) + "." + parts[2]

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	sig[0] ^= 0xff
	forgedSig := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sig)

	_, err = f.verifier.Verify(forgedPayload, auth.ScopeContextRead)
	assert.ErrorIs(t, err, auth.ErrBadSignature)
	_, err = f.verifier.Verify(forgedSig, auth.ScopeContextRead)
	assert.ErrorIs(t, err, auth.ErrBadSignature)
}

func TestVerifyRejectsOtherKey(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	other := newFixture(t)
	_, err := other.verifier.Verify(issue(t, f), auth.ScopeContextRead)
	assert.ErrorIs(t, err, auth.ErrBadSignature)
}

func TestVerifyRejectsOtherAlgorithms(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	parts := strings.Split(issue(t, f), ".")
	for _, alg := range []string{"none", "HS256", "RS256"} {
		header := b64(map[string]string{"alg": alg, "typ": "JWT"})
		for _, sig := range []string{"", parts[2]} {
			_, err := f.verifier.Verify(header+"."+parts[1]+"."+sig, auth.ScopeContextRead)
			assert.ErrorIs(t, err, auth.ErrUnsupportedAlg, alg)
		}
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	for _, token := range []string{"", "abc", "a.b", "a.b.c.d", "!!!.###.$$$"} {
		_, err := f.verifier.Verify(token, auth.ScopeContextRead)
		assert.ErrorIs(t, err, auth.ErrMalformed, token)
	}
}

func TestVerifyRejectsExpired(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	token := issue(t, f)

	f.now = t0.Add(ttl - time.Second)
	_, err := f.verifier.Verify(token, auth.ScopeContextRead)
	assert.NoError(t, err)

	f.now = t0.Add(ttl)
	_, err = f.verifier.Verify(token, auth.ScopeContextRead)
	assert.ErrorIs(t, err, auth.ErrExpired)
}

func TestVerifyRejectsIssuerAndAudience(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	token := issue(t, f)

	v := *f.verifier
	v.Audience = "dor-user-api"
	_, err := v.Verify(token, auth.ScopeContextRead)
	assert.ErrorIs(t, err, auth.ErrAudience)

	v = *f.verifier
	v.Issuer = "someone-else"
	_, err = v.Verify(token, auth.ScopeContextRead)
	assert.ErrorIs(t, err, auth.ErrIssuer)
}

func TestVerifyRequiresScope(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	g := grant()
	g.Scopes = []string{auth.ScopeContextRead}
	token, _, err := f.issuer.Issue(g)
	require.NoError(t, err)

	_, err = f.verifier.Verify(token, auth.ScopeArtifactWrite)
	assert.ErrorIs(t, err, auth.ErrScope)
	_, err = f.verifier.Verify(token, "decision:write")
	assert.ErrorIs(t, err, auth.ErrScope)
}

func TestVerifyRequiresActiveExecution(t *testing.T) {
	t.Skip("pendiente de decisión: algoritmo y scopes del JWT de agente; ver doc/historias_pendientes/jwt_agente.md")
	f := newFixture(t)
	token := issue(t, f)

	f.active["EX-183"] = false
	_, err := f.verifier.Verify(token, auth.ScopeContextRead)
	assert.ErrorIs(t, err, auth.ErrExecutionInactive)
}
