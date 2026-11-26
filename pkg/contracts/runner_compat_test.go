package contracts

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func publishAction() RunnerAction {
	return RunnerAction{
		ID: "WI-1", Kind: KindPublishTask, Attempt: 2, ExecutionID: "T-1", StepID: "publish", StoryID: "I-1",
		Workspace: &Workspace{RepoPath: "/r", Branch: "forge/idea", BaseRef: "main", StoryBranch: true, StoryBaseSHA: "abc", StoryExpectedBase: "def",
			Task: &WorkspaceTask{Index: 1, ID: "U1", Branch: "agent_1"}},
		PublishTask: &PublishTaskSpec{Phase: PublishPrepare, OperationID: "PU-1", StoryID: "I-1", TaskID: "U1", Title: "Add", StoryBranch: "forge/idea",
			ExpectedTip: "e", TaskBranch: "agent_1", SourceTip: "s", PrivateRef: "refs/forge/stories/I-1/tasks/PU-1"},
	}
}

func TestLegacyRunnerActionUsesTheOldNames(t *testing.T) {
	raw, err := LegacyRunnerAction(publishAction())
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))

	assert.Equal(t, "publish_unit", got["kind"])
	assert.Equal(t, "T-1", got["task_id"], "the execution was the task")
	assert.Equal(t, "I-1", got["idea_id"])
	assert.NotContains(t, got, "execution_id")
	assert.NotContains(t, got, "story_id")
	assert.NotContains(t, got, "publish_task")

	spec := got["publish_unit"].(map[string]any)
	assert.Equal(t, "U1", spec["unit_id"])
	assert.Equal(t, "forge/idea", spec["idea_branch"])
	assert.Equal(t, "agent_1", spec["unit_branch"])
	assert.Equal(t, "refs/forge/ideas/I-1/units/PU-1", spec["private_ref"], "an old runner keeps its hidden refs where it knows them")
	assert.Equal(t, "I-1", spec["idea_id"])
	assert.NotContains(t, spec, "task_id")

	ws := got["workspace"].(map[string]any)
	assert.Equal(t, true, ws["idea_branch"])
	assert.Equal(t, "abc", ws["idea_base_sha"])
	assert.Equal(t, "def", ws["idea_expected_base"])
	assert.Contains(t, ws, "unit")
	assert.NotContains(t, ws, "task")
}

func TestLegacyRunnerActionOfTheOtherKinds(t *testing.T) {
	raw, err := LegacyRunnerAction(RunnerAction{ID: "CL-1", Kind: KindCleanupStory, StepID: KindCleanupStory, StoryID: "I-1",
		CleanupStory: &CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"}, TaskBranches: []string{"agent_1"},
			Candidates: []CleanupCandidate{{OperationID: "IO-1", Ref: "refs/heads/x", StoryBranch: "forge/idea"}}}})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, "cleanup_idea", got["kind"])
	assert.Equal(t, "cleanup_idea", got["step_id"])
	spec := got["cleanup_idea"].(map[string]any)
	assert.Equal(t, []any{"T-1"}, spec["tasks"])
	assert.Equal(t, []any{"agent_1"}, spec["unit_branches"])
	assert.Equal(t, "I-1", spec["idea_id"])
	assert.Equal(t, "forge/idea", spec["candidates"].([]any)[0].(map[string]any)["idea_branch"])

	raw, err = LegacyRunnerAction(RunnerAction{ID: "A", Kind: "agent", ExecutionID: "T-1", Agent: &AgentSpec{AgentType: "claude", Spec: "s",
		Task: &AgentTask{ID: "U1", Index: 1, Total: 2}, TaskBase: "b", PreviousTasks: []TaskSummary{{ID: "U0", Summary: "done"}}}})
	require.NoError(t, err)
	got = nil
	require.NoError(t, json.Unmarshal(raw, &got))
	agent := got["agent"].(map[string]any)
	assert.Contains(t, agent, "unit")
	assert.Equal(t, "b", agent["unit_base"])
	assert.Contains(t, agent, "previous_units")
	assert.Equal(t, "T-1", got["task_id"])

	raw, err = LegacyRunnerAction(RunnerAction{ID: "I", Kind: KindIntegrate, Integrate: &IntegrateSpec{TargetBranch: "main", Commit: "c", Tasks: 3}})
	require.NoError(t, err)
	got = nil
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.EqualValues(t, 3, got["integrate"].(map[string]any)["units"])
}

// The runner reads what the server gives to an old runner, and the server
// reads what an old runner returns: the same data, whichever the format.
func TestRunnerActionReadsBothFormats(t *testing.T) {
	want := publishAction()

	current, err := json.Marshal(want)
	require.NoError(t, err)
	var fromCurrent RunnerAction
	require.NoError(t, json.Unmarshal(current, &fromCurrent))
	assert.Equal(t, want, fromCurrent)

	legacy, err := LegacyRunnerAction(want)
	require.NoError(t, err)
	var fromLegacy RunnerAction
	require.NoError(t, json.Unmarshal(legacy, &fromLegacy))
	want.PublishTask.PrivateRef = "refs/forge/ideas/I-1/units/PU-1"
	assert.Equal(t, want, fromLegacy)
	assert.Equal(t, KindPublishTask, fromLegacy.Kind, "the kind is normalised")
}

func TestStoredWorkItemPayloadOfTheOldFormat(t *testing.T) {
	const payload = `{"task_id":"T-1","idea_id":"I-1","step_id":"cleanup_idea","kind":"cleanup_idea",
		"cleanup_idea":{"operation_id":"CL-1","idea_id":"I-1","tasks":["T-1"],"unit_branches":["agent_1"],"candidates":[{"operation_id":"IO-1","ref":"r","idea_branch":"forge/idea"}]}}`
	var a RunnerAction
	require.NoError(t, json.Unmarshal([]byte(payload), &a))
	assert.Equal(t, "T-1", a.ExecutionID)
	assert.Equal(t, "I-1", a.StoryID)
	assert.Equal(t, KindCleanupStory, a.Kind)
	assert.Equal(t, KindCleanupStory, a.StepID)
	require.NotNil(t, a.CleanupStory)
	assert.Equal(t, []string{"T-1"}, a.CleanupStory.Executions)
	assert.Equal(t, []string{"agent_1"}, a.CleanupStory.TaskBranches)
	assert.Equal(t, "I-1", a.CleanupStory.StoryID)
	assert.Equal(t, "forge/idea", a.CleanupStory.Candidates[0].StoryBranch)
}

func TestOutputsOfAnOldRunnerAreRead(t *testing.T) {
	var pub PublishTaskOutput
	require.NoError(t, json.Unmarshal([]byte(`{"outcome":"idea_moved","idea_tip":"abc","private_ref":"refs/forge/ideas/I-1/units/PU-1"}`), &pub))
	assert.Equal(t, "abc", pub.StoryTip)

	var agent AgentOutput
	require.NoError(t, json.Unmarshal([]byte(`{"outcome":"delivered","commit":"c","session_id":"s","handoff":{"summary":"x"},
		"unit_base":"b","idea_branch":{"name":"forge/idea","target":"main","base_sha":"s"},"unit_branch":{"name":"agent_1","base_sha":"s"}}`), &agent))
	assert.Equal(t, "b", agent.TaskBase)
	require.NotNil(t, agent.StoryBranch)
	assert.Equal(t, "forge/idea", agent.StoryBranch.Name)
	require.NotNil(t, agent.TaskBranch)
	assert.Equal(t, "agent_1", agent.TaskBranch.Name)
	assert.JSONEq(t, `{"summary":"x"}`, string(agent.Handoff))

	var prep IntegrationPrepareOutput
	require.NoError(t, json.Unmarshal([]byte(`{"outcome":"prepared","idea_tip":"t","idea_tree":"tr"}`), &prep))
	assert.Equal(t, "t", prep.StoryTip)
	assert.Equal(t, "tr", prep.StoryTree)

	var fm FailureMetrics
	require.NoError(t, json.Unmarshal([]byte(`{"duration_ms":3,"unit_base":"b"}`), &fm))
	assert.Equal(t, "b", fm.TaskBase)
}

func TestNewOutputsAreWrittenWithTheNewNames(t *testing.T) {
	raw, err := json.Marshal(PublishTaskOutput{Outcome: OutcomePublished, StoryTip: "abc"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"outcome":"published","story_tip":"abc"}`, string(raw))
}

func TestSpeaksAgile(t *testing.T) {
	assert.True(t, SpeaksAgile([]string{CapabilityAgent, CapabilityAgileV1}))
	assert.False(t, SpeaksAgile([]string{CapabilityAgent, CapabilityStoryBranches}))
	assert.False(t, SpeaksAgile(nil), "a runner that announces nothing is an old one")
	assert.Equal(t, KindPublishTask, NormalizeRunnerKind("publish_unit"))
	assert.Equal(t, KindCleanupStory, NormalizeRunnerKind("cleanup_idea"))
	assert.Equal(t, "agent", NormalizeRunnerKind("agent"))
	assert.Equal(t, "publish_unit", LegacyRunnerKind(KindPublishTask))
}

// fill sets every exported field of v to a non-zero value, so that a test sees
// every key a type can write. Raw JSON and times are left alone.
func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Float64:
		v.SetFloat(1)
	case reflect.Ptr:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				fill(v.Field(i))
			}
		}
	}
}

func oldKeys(t *testing.T, path string, v any) {
	t.Helper()
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			// The old vocabulary has task_id for the execution and tasks for the
			// executions of a cleanup.
			if (path == "action" && k == "task_id") || (path == "action.cleanup_idea" && k == "tasks") {
				continue
			}
			assert.NotRegexp(t, `^(story_|task|execution|previous_tasks|publish_task|cleanup_story)`, k, path)
			oldKeys(t, path+"."+k, child)
		}
	case []any:
		for _, child := range v {
			oldKeys(t, path+"[]", child)
		}
	}
}

// Every object of an action that the old runners read is translated: no key of
// the new vocabulary is left, and the runner (or the server) reads it back as
// it was.
func TestLegacyRunnerActionTranslatesEveryObject(t *testing.T) {
	var full RunnerAction
	fill(reflect.ValueOf(&full).Elem())
	full.Plan, full.Review, full.Elaborate = nil, nil, nil
	// The branches and the report of a Task have no old format: older runners never get them.
	full.CreateTaskBranch, full.MergeTask, full.TaskReport = nil, nil, nil
	// Nor do they know the instructions file: it is not sent to them.
	full.Agent.Instructions = nil
	full.Kind = KindPublishTask
	full.PublishTask.PrivateRef = "refs/forge/stories/I-1/tasks/PU-1"

	raw, err := LegacyRunnerAction(full)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	oldKeys(t, "action", got)
	for _, key := range legacyActionObjects {
		assert.Contains(t, got, key, "the translator covers %s and the test fills it", key)
	}
	assert.Equal(t, "publish_unit", got["kind"])

	var back RunnerAction
	require.NoError(t, json.Unmarshal(raw, &back))
	full.PublishTask.PrivateRef = "refs/forge/ideas/I-1/units/PU-1"
	// The kind was "x" when it was filled: only the translated one differs.
	assert.Equal(t, full.Workspace, back.Workspace)
	assert.Equal(t, full.PublishTask, back.PublishTask)
	assert.Equal(t, full.Agent, back.Agent)
	assert.Equal(t, full.Tool, back.Tool)
	assert.Equal(t, full.Integrate, back.Integrate)
	assert.Equal(t, full.SyncTarget, back.SyncTarget)
	assert.Equal(t, full.IntegrationPrepare, back.IntegrationPrepare)
	assert.Equal(t, full.IntegrationPublish, back.IntegrationPublish)
	assert.Equal(t, full.IntegrationCancel, back.IntegrationCancel)
	assert.Equal(t, full.IntegrationAdopt, back.IntegrationAdopt)
	assert.Equal(t, full.CleanupStory, back.CleanupStory)
	assert.Equal(t, full.ResolveConflicts, back.ResolveConflicts)
	assert.Equal(t, full.ExecutionID, back.ExecutionID)
	assert.Equal(t, full.StoryID, back.StoryID)
}

// The id of a step of the workflow is the user's: it is not renamed as a kind.
func TestStepIDIsOnlyRenamedWithItsKind(t *testing.T) {
	for _, step := range []string{"publish_task", "publish_unit", "cleanup_story", "cleanup_idea"} {
		raw, err := LegacyRunnerAction(RunnerAction{ID: "A", Kind: "agent", StepID: step})
		require.NoError(t, err)
		var got map[string]any
		require.NoError(t, json.Unmarshal(raw, &got))
		assert.Equal(t, step, got["step_id"])

		var back RunnerAction
		require.NoError(t, json.Unmarshal(raw, &back))
		assert.Equal(t, step, back.StepID)
		assert.Equal(t, "agent", back.Kind)
	}
}

// The cleanup is a step of its own: its step_id is its kind, and follows it in
// both directions.
func TestStepIDFollowsTheKindOfTheCleanup(t *testing.T) {
	raw, err := LegacyRunnerAction(RunnerAction{ID: "CL-1", Kind: KindCleanupStory, StepID: KindCleanupStory})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, "cleanup_idea", got["kind"])
	assert.Equal(t, "cleanup_idea", got["step_id"])

	var back RunnerAction
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, KindCleanupStory, back.Kind)
	assert.Equal(t, KindCleanupStory, back.StepID)

	var current RunnerAction
	require.NoError(t, json.Unmarshal([]byte(`{"id":"CL-1","kind":"cleanup_story","step_id":"cleanup_story"}`), &current))
	assert.Equal(t, KindCleanupStory, current.Kind)
	assert.Equal(t, KindCleanupStory, current.StepID)

	// An old kind with a step that is not it (a step of the workflow named
	// like the kind of another action) keeps its id.
	var other RunnerAction
	require.NoError(t, json.Unmarshal([]byte(`{"id":"A","kind":"publish_unit","step_id":"cleanup_idea"}`), &other))
	assert.Equal(t, KindPublishTask, other.Kind)
	assert.Equal(t, "cleanup_idea", other.StepID)
}

// The actions of the branches of a Task have no old format: they are written
// and read with the current names, and the destination of a Subtask's squash
// is its Task's branch.
func TestTaskBranchActionsRoundTrip(t *testing.T) {
	a := RunnerAction{ID: "WI-2", Kind: KindMergeTask, ExecutionID: "T-1", StepID: "merge", StoryID: "I-1",
		Workspace: &Workspace{RepoPath: "/r", Branch: "forge/idea", Task: &WorkspaceTask{Index: 3, ID: "big", ParentBranch: "forge/idea-task-big", Candidate: "c"}},
		MergeTask: &MergeTaskSpec{Phase: PublishPrepare, OperationID: "MT-1", TaskID: "big", Title: "Fusiona", StoryBranch: "forge/idea", ExpectedTip: "e",
			TaskBranch: "forge/idea-task-big", SourceTip: "s", PrivateRef: "refs/forge/stories/I-1/tasks/MT-1"},
		CreateTaskBranch: &CreateTaskBranchSpec{OperationID: "TB-1", TaskID: "big", StoryBranch: "forge/idea", ExpectedTip: "e", Branch: "forge/idea-task-big"}}
	raw, err := json.Marshal(a)
	require.NoError(t, err)
	var back RunnerAction
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, a, back)
	assert.Contains(t, string(raw), `"parent_branch":"forge/idea-task-big"`)
	assert.Equal(t, KindMergeTask, NormalizeRunnerKind(KindMergeTask))
	assert.Equal(t, KindCreateTaskBranch, LegacyRunnerKind(KindCreateTaskBranch), "no old name: older runners never receive them")

	spec := PublishTaskSpec{StoryBranch: "forge/idea"}
	assert.Equal(t, "forge/idea", spec.Destination())
	spec.IntoBranch = "forge/idea-task-big"
	assert.Equal(t, "forge/idea-task-big", spec.Destination())
}
