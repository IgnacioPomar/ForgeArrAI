package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func parse(t *testing.T, raw string) handoff {
	t.Helper()
	h, obj, err := parseHandoff([]byte(raw))
	require.NoError(t, err)
	require.NotNil(t, obj)
	return h
}

func TestParseHandoff(t *testing.T) {
	_, _, err := parseHandoff([]byte(`[1]`))
	assert.ErrorContains(t, err, "not a JSON object")
	_, _, err = parseHandoff([]byte(`{"summary": 3}`))
	assert.ErrorContains(t, err, "malformed field")
	_, obj, err := parseHandoff([]byte(`{"summary":"x","extra":{"k":1}}`))
	require.NoError(t, err)
	assert.Contains(t, obj, "extra", "unknown fields are kept")
}

func TestNeedsHuman(t *testing.T) {
	ask, err := parse(t, `{"outcome":"needs_human","questions":[" Which db? ","", "Which port?"]}`).needsHuman()
	require.NoError(t, err)
	assert.Equal(t, []string{"Which db?", "Which port?"}, ask.Questions)

	ask, err = parse(t, `{"outcome":"needs_human","redesign_request":{"reason":" r ","proposal":"p"}}`).needsHuman()
	require.NoError(t, err)
	assert.Equal(t, &contracts.RedesignRequest{Reason: "r", Proposal: "p"}, ask.Redesign)
	assert.Equal(t, "rediseño — r", needsHumanLine(ask))

	for name, raw := range map[string]string{
		"nothing":      `{"outcome":"needs_human"}`,
		"blank":        `{"outcome":"needs_human","questions":["  "]}`,
		"both":         `{"outcome":"needs_human","questions":["q"],"redesign_request":{"reason":"r","proposal":"p"}}`,
		"no proposal":  `{"outcome":"needs_human","redesign_request":{"reason":"r"}}`,
		"no reason":    `{"outcome":"needs_human","redesign_request":{"proposal":"p"}}`,
		"empty object": `{"outcome":"needs_human","redesign_request":{}}`,
	} {
		_, err := parse(t, raw).needsHuman()
		assert.Error(t, err, name)
	}
}

func TestValidFindings(t *testing.T) {
	_, err := parse(t, `{"summary":"s"}`).validFindings()
	assert.ErrorContains(t, err, `"findings" array`, "forgetting the key is not 'nothing found'")

	got, err := parse(t, `{"findings":[]}`).validFindings()
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = parse(t, `{"findings":[{"severity":" Blocker ","title":" Nil deref ","file":"a.go"}]}`).validFindings()
	require.NoError(t, err)
	assert.Equal(t, []contracts.Finding{{Severity: "blocker", Title: "Nil deref", File: "a.go"}}, got)

	_, err = parse(t, `{"findings":[{"severity":"huge","title":"t"}]}`).validFindings()
	assert.ErrorContains(t, err, "severity")
	_, err = parse(t, `{"findings":[{"severity":"nit","title":" "}]}`).validFindings()
	assert.ErrorContains(t, err, "no title")
}

// A server prompt gets what it forgot of the protocol, and nothing it already
// says; the built-in rules carry the same sections.
func TestOutputRulesOfServerPrompts(t *testing.T) {
	spec := &contracts.AgentSpec{Output: outputFindings}
	got := withOutputRules("Review it.", spec, "/tmp/h.json")
	assert.Contains(t, got, "Write the handoff as a JSON object to /tmp/h.json")
	assert.Contains(t, got, `"outcome": "needs_human"`)
	assert.Contains(t, got, `"severity": "blocker"`)

	full := "Write to /tmp/h.json. needs_human… " + `"severity"`
	assert.Equal(t, full, withOutputRules(full, spec, "/tmp/h.json"))

	plain := withOutputRules("Do it.", &contracts.AgentSpec{}, "/tmp/h.json")
	assert.NotContains(t, plain, "severity")

	action := &contracts.RunnerAction{Workspace: &contracts.Workspace{Branch: "b"}, Agent: spec}
	assert.Contains(t, implementPrompt(action, "/tmp/h.json"), "## Output: findings")
	assert.Contains(t, implementPrompt(action, "/tmp/h.json"), "## When you cannot go on")
	action.Agent = &contracts.AgentSpec{}
	assert.NotContains(t, implementPrompt(action, "/tmp/h.json"), "## Output: findings")
}
