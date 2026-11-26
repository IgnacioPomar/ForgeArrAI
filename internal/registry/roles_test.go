package registry_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/registry"
	"dor/pkg/contracts"
)

// The conflict resolver runs the prompt conflict-resolver@2 with Sonnet
// unless the server sets another model; the task fixes both.
func TestTheConflictResolverRole(t *testing.T) {
	role, ok := registry.Role(contracts.RoleConflictResolver)
	assert.True(t, ok)
	assert.Equal(t, registry.ConflictResolver, role)
	assert.Equal(t, "conflict-resolver@2", role.Prompt)
	assert.Equal(t, "claude-sonnet-5-5", role.Model(""))
	assert.Equal(t, "claude-opus-5-5", role.Model("claude-opus-5-5"))
	_, ok = registry.Role("nobody")
	assert.False(t, ok)

	p := &contracts.PinnedPrompt{Ref: role.Prompt, Sha256: "sha", Content: "x"}
	assert.Equal(t, &contracts.AgentRole{Role: contracts.RoleConflictResolver, Model: "claude-sonnet-5-5", Prompt: p}, role.Pin("", p))
	assert.Equal(t, &contracts.AgentRole{Role: contracts.RoleConflictResolver, Model: "m"}, role.Pin("m", nil))
}

func TestTaskReporterIsHaikuAndPinsItsSkill(t *testing.T) {
	r, ok := registry.Role(contracts.RoleTaskReporter)
	assert.True(t, ok)
	assert.Equal(t, "task-reporter@1", r.Prompt)
	assert.Equal(t, "claude-haiku-5-5", r.Model(""))
	assert.Equal(t, "other", r.Pin("other", nil).Model)
}
