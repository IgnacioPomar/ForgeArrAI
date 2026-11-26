package registry

import (
	"slices"

	"dor/pkg/contracts"
)

// AgentRole is an agent of the platform that no step of a flow declares: the
// versioned prompt it runs with (key@version, a published prompt seeded by
// the migrations) and the model it runs with unless the server sets
// another. The task fixes both when it is created (contracts.AgentRole), so
// every attempt of the role runs with them.
type AgentRole struct {
	Name         string
	Prompt       string
	DefaultModel string
}

// ConflictResolver resolves the conflicts of the merge of an idea into its
// target (contracts.KindResolveConflicts). Sonnet by default: the work is
// bounded by the conflicts, and its resolution is verified, checked by the
// gate and reviewed by an adversary.
var ConflictResolver = AgentRole{Name: contracts.RoleConflictResolver, Prompt: "conflict-resolver@2", DefaultModel: "claude-sonnet-5-5"}

// TaskReporter writes the report of a Task split into Subtasks
// (contracts.KindTaskReport): read only, a cheap model, because it only
// condenses what the Subtasks already reported.
var TaskReporter = AgentRole{Name: contracts.RoleTaskReporter, Prompt: "task-reporter@1", DefaultModel: "claude-haiku-5-5"}

// roles are the agent roles of the platform.
var roles = []AgentRole{ConflictResolver, TaskReporter}

// Role returns the agent role name.
func Role(name string) (AgentRole, bool) {
	i := slices.IndexFunc(roles, func(r AgentRole) bool { return r.Name == name })
	if i < 0 {
		return AgentRole{}, false
	}
	return roles[i], true
}

// Model is the model the role runs with: model when the server sets one,
// its default otherwise.
func (r AgentRole) Model(model string) string {
	if model != "" {
		return model
	}
	return r.DefaultModel
}

// Pin fixes the role for a task with model (see Model) and its pinned
// prompt (nil: the built-in prompt of the runner).
func (r AgentRole) Pin(model string, prompt *contracts.PinnedPrompt) *contracts.AgentRole {
	return &contracts.AgentRole{Role: r.Name, Model: r.Model(model), Prompt: prompt}
}
