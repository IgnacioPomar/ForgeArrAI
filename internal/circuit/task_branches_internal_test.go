package circuit

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/work"
	"dor/pkg/contracts"
)

// An action that publishes into the branch of a Task, or runs in the worktree
// of a Subtask that starts from one, is only for runners that announce
// task-branches, whatever its kind: any other would ignore the fields and
// work on the branch of the story.
func TestActionsOfASubtaskRequireTaskBranches(t *testing.T) {
	sub := &contracts.Workspace{Task: &contracts.WorkspaceTask{ID: "s1", ParentBranch: "forge/x-task-big"}}
	plain := &contracts.Workspace{Task: &contracts.WorkspaceTask{ID: "s1"}}
	storyBranches := work.Capabilities(contracts.CapabilityStoryBranches)

	for name, c := range map[string]struct {
		capability string
		action     contracts.RunnerAction
		want       string
	}{
		"publish into a Task": {storyBranches, contracts.RunnerAction{PublishTask: &contracts.PublishTaskSpec{IntoBranch: "forge/x-task-big"}},
			work.Capabilities(contracts.CapabilityStoryBranches, contracts.CapabilityTaskBranches)},
		"publish into the story": {storyBranches, contracts.RunnerAction{PublishTask: &contracts.PublishTaskSpec{}}, storyBranches},
		"agent of a Subtask":     {"implement", contracts.RunnerAction{Workspace: sub}, work.Capabilities("implement", contracts.CapabilityTaskBranches)},
		"tool of a Subtask":      {"", contracts.RunnerAction{Workspace: sub}, contracts.CapabilityTaskBranches},
		"agent of a Task":        {"implement", contracts.RunnerAction{Workspace: plain}, "implement"},
		"no workspace":           {"", contracts.RunnerAction{}, ""},
		"already required": {work.Capabilities(contracts.CapabilityTaskBranches), contracts.RunnerAction{Workspace: sub},
			contracts.CapabilityTaskBranches},
	} {
		assert.Equal(t, c.want, withTaskBranches(c.capability, c.action), name)
	}
	assert.False(t, work.HasCapability([]string{contracts.CapabilityAgent, contracts.CapabilityStoryBranches, contracts.CapabilityAgileV1},
		withTaskBranches(storyBranches, contracts.RunnerAction{PublishTask: &contracts.PublishTaskSpec{IntoBranch: "b"}})),
		"an older runner does not get it")
}
