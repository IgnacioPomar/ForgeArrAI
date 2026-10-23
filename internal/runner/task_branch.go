package runner

import (
	"context"
	"fmt"
	"log/slog"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// runCreateTaskBranch creates the branch of a Task with Subtasks, without AI
// and without a worktree (it is never checked out; see CreateTaskBranchSpec).
// The branch starts at the published tip of the story, which does not move,
// and is marked with the execution and the Task, so that a runner that lost
// the report finds it again. A story that is not at the expected tip is an
// outcome; only an action that cannot be run as it was asked is a failure.
func (w *Worker) runCreateTaskBranch(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.CreateTaskBranchOutput, error) {
	spec, ws := action.CreateTaskBranch, action.Workspace
	if err := checkTaskBranchSpec(spec, ws, action.ExecutionID); err != nil {
		return contracts.CreateTaskBranchOutput{}, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return contracts.CreateTaskBranchOutput{}, workspaceError(err)
	}
	story, expected := spec.StoryBranch, spec.ExpectedTip
	var createdStory *contracts.StoryBranchCreated
	if ws.StoryBranch && ws.StoryBaseSHA == "" {
		// The Task is the first thing the execution runs: the branch of the
		// story does not exist yet. It is created here, from the base of the
		// workspace, and reported until the server has recorded it.
		if createdStory, err = ensureStoryRef(ctx, w.cfg.RepoRoot, action.ExecutionID, ws); err != nil {
			return contracts.CreateTaskBranchOutput{}, workspaceError(err)
		}
		story, expected = createdStory.Name, createdStory.BaseSHA
	}
	out, err := createTaskBranch(ctx, repo, action.ExecutionID, spec, story, expected)
	out.StoryBranch = createdStory
	if err != nil {
		return out, workspaceError(err)
	}
	w.hub.Line(PanelTools, taskBranchLine(spec, out))
	return out, nil
}

func checkTaskBranchSpec(spec *contracts.CreateTaskBranchSpec, ws *contracts.Workspace, executionID string) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("create_task_branch without its spec")
	case ws == nil:
		return unsupported("create_task_branch without a workspace")
	case executionID == "":
		return unsupported("create_task_branch without an execution")
	case spec.OperationID == "" || spec.TaskID == "":
		return unsupported("create_task_branch without operation or task")
	case spec.ExpectedTip == "" && !(ws.StoryBranch && ws.StoryBaseSHA == ""):
		return unsupported("create_task_branch without the expected tip of a story branch that exists")
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.Branch):
		return unsupported("create_task_branch with an invalid story branch %q or task branch %q", spec.StoryBranch, spec.Branch)
	case spec.StoryBranch == spec.Branch:
		return unsupported("create_task_branch of the branch %q onto the story branch itself", spec.Branch)
	}
	return nil
}

// createTaskBranch finds or creates the branch of the Task.
func createTaskBranch(ctx context.Context, repo, executionID string, spec *contracts.CreateTaskBranchSpec, story, expectedTip string) (contracts.CreateTaskBranchOutput, error) {
	var out contracts.CreateTaskBranchOutput
	storyTip, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+story)
	if err != nil {
		return out, invalidPublication("the branch of the historia %s is not in %s", story, repo)
	}
	out.StoryTip = storyTip
	if name := findTaskBranch(ctx, repo, executionID, spec.TaskID); name != "" {
		// Created by an earlier action whose result was lost.
		tip, err := git(ctx, repo, "rev-parse", "--verify", "refs/heads/"+name)
		if err != nil {
			return out, err
		}
		base, _ := git(ctx, repo, "config", "--get", "branch."+name+"."+storyBaseKey)
		out.Outcome, out.Branch, out.BaseSHA, out.Tip = contracts.OutcomeCreated, name, base, tip
		return out, nil
	}
	expected, err := git(ctx, repo, "rev-parse", "--verify", expectedTip+"^{commit}")
	if err != nil {
		return out, invalidPublication("the published tip of the historia %s is not in %s", expectedTip, repo)
	}
	if storyTip != expected {
		out.Outcome = contracts.OutcomeStoryMoved
		out.Reason = fmt.Sprintf("la rama de la historia %s está en %s, no en su punta publicada %s: no se crea la rama de la Task", story, short(storyTip), short(expected))
		return out, nil
	}
	name, err := createRefAtomic(ctx, repo, spec.Branch, storyTip)
	if err != nil {
		return out, err
	}
	if err := setBranchConfig(ctx, repo, name, map[string]string{storyBaseKey: storyTip, forgeExecutionKey: executionID, forgeParentKey: spec.TaskID}); err != nil {
		dropBranch(ctx, repo, name, storyTip)
		return out, err
	}
	out.Outcome, out.Branch, out.BaseSHA, out.Tip = contracts.OutcomeCreated, name, storyTip, storyTip
	return out, nil
}

// findTaskBranch is the branch of repo that the execution created for the
// Task taskID; "" when there is none.
func findTaskBranch(ctx context.Context, repo, executionID, taskID string) string {
	mine := map[string]bool{}
	for _, name := range branchesWith(ctx, repo, forgeExecutionKey, executionID) {
		mine[name] = true
	}
	for _, name := range branchesWith(ctx, repo, forgeParentKey, taskID) {
		if mine[name] {
			return name
		}
	}
	return ""
}

// taskBranchLine is the panel line of a create_task_branch action.
func taskBranchLine(spec *contracts.CreateTaskBranchSpec, out contracts.CreateTaskBranchOutput) string {
	if out.Outcome == contracts.OutcomeCreated {
		return fmt.Sprintf("✔ Task %s: rama %s en %s (sobre %s)", spec.TaskID, out.Branch, short(out.Tip), spec.StoryBranch)
	}
	return fmt.Sprintf("✖ Task %s sin rama (%s): %s", spec.TaskID, out.Outcome, out.Reason)
}
