package planning

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// There is no limit on the number of units; invalid ones are corrected or
// dropped with a warning, never failing the round. A proposed model or
// effort is only reported: selectTasks ignores it.
func TestNormalizeTasks(t *testing.T) {
	var tasks []contracts.PlanTask
	for i := range 12 {
		tasks = append(tasks, contracts.PlanTask{ID: fmt.Sprintf("u%d", i), Title: fmt.Sprintf("Unit %d", i)})
	}
	tasks = append(tasks,
		contracts.PlanTask{ID: "Big Design", Title: " Design "},
		contracts.PlanTask{ID: "big_design", Title: "Again", Model: " claude-opus-5-5 ", Effort: "MAX"},
		contracts.PlanTask{ID: "x", Title: "  "},
	)
	splits := []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}, {Title: "", Body: "nothing"}}

	got, gotSplits, warnings := normalizeTasks(tasks, splits)
	require.Len(t, got, 14)
	assert.Equal(t, "u0", got[0].ID)
	assert.Equal(t, contracts.PlanTask{ID: "big_design", Title: "Design"}, got[12])
	assert.Equal(t, "big_design_2", got[13].ID)
	assert.Equal(t, "claude-opus-5-5", got[13].Model)
	assert.Equal(t, "max", got[13].Effort)
	assert.Equal(t, []contracts.SplitSuggestion{{Title: "Web UI", Body: "A page", Reason: "unrelated"}}, gotSplits)
	joined := strings.Join(warnings, "\n")
	assert.Contains(t, joined, `task "big_design_2": the proposed model "claude-opus-5-5" and effort "max" are ignored`)
	assert.Contains(t, joined, "task 15 dropped")
	assert.Contains(t, joined, "split suggestion 2 dropped")
}

// The reviewer sees the scores and the risk of a scored unit, and the model
// and effort of a unit of a plan that predates the policy.
func TestReviewInputListsTasks(t *testing.T) {
	scored := ScoredTask("api", 1, 0, 1, 2, "R2")
	scored.Title = "API"
	in := reviewInput("CLI", 1, "Add a CLI", nil, nil, 2, "# Plan",
		[]contracts.PlanTask{{ID: "sub", Title: "Add Sub", Complexity: "low", ComplexityReason: "trivial", Model: "claude-haiku-5-5", Effort: "low"}, scored},
		[]contracts.SplitSuggestion{{Title: "Web UI", Reason: "unrelated"}})
	assert.Contains(t, in, "## Tasks")
	assert.Contains(t, in, "1. **Add Sub** (`sub`) — complexity low (trivial); model `claude-haiku-5-5`, effort `low`")
	assert.Contains(t, in, "2. **API** (`api`) — points: uncertainty 1, coupling 0, coordination 1, verification 2 (total 4); risk R2")
	assert.Contains(t, in, "- **Web UI**: unrelated")
}

// The planner is not offered models: it is told the bands and the
// exceptions of the active policy.
func TestPromptExplainsPolicy(t *testing.T) {
	pol := testPolicy()
	p := statelessPrompt(roundContext{Title: "X", Round: 1, MaxRounds: 3, Policy: &pol, PolicyVersion: 3})
	assert.Contains(t, p, "Bands of the selection policy (version 3)")
	assert.Contains(t, p, "- 0–2: `claude-haiku-5-5`, effort `low`")
	assert.Contains(t, p, "- 7–8: `claude-opus-5-5`, effort `high` (revisar división)")
	assert.Contains(t, p, "models: `claude-opus-5-5`, `claude-fable-5-1`; efforts: `high`, `xhigh`, `max`")
	assert.Contains(t, p, "A person must approve it")
	assert.NotContains(t, p, "for `model`")

	p = statelessPrompt(roundContext{Title: "X", Round: 1, MaxRounds: 3})
	assert.Contains(t, p, "No selection policy is published yet")
}

// A unit model that is no longer allowed falls back to the execution model
// with a warning; no units is one implicit unit with the execution model.
func TestExecutionTasksDefaultModel(t *testing.T) {
	s := &Service{cfg: Config{PlanModels: []string{"claude-opus-5-5", "claude-haiku-5-5"}}}
	tasks, models, warnings, err := s.executionTasks([]contracts.PlanTask{
		{ID: "a", Title: "A", Goal: "g", ScopeMarkdown: "s", Model: "claude-opus-5-5", Effort: "high"},
		{ID: "b", Title: "B", Model: "gone-model"},
		{ID: "c", Title: "C"},
	}, "claude-haiku-5-5", nil)
	require.NoError(t, err)
	require.Len(t, tasks, 3)
	assert.Equal(t, contracts.ExecutionTask{ID: "a", Title: "A", Spec: "# A\n\nGoal: g\n\n## Scope\n\ns", Model: "claude-opus-5-5", Effort: "high"}, tasks[0])
	assert.Equal(t, "claude-haiku-5-5", tasks[1].Model)
	assert.Equal(t, "claude-haiku-5-5", tasks[2].Model)
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-5-5"}, models)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], `"gone-model" no está permitido`)

	tasks, models, warnings, err = s.executionTasks(nil, "claude-haiku-5-5", nil)
	require.NoError(t, err)
	assert.Empty(t, tasks)
	assert.Equal(t, []string{"claude-haiku-5-5"}, models)
	assert.Empty(t, warnings)
}

// A failure names the unit that failed and keeps the earlier ones.
func TestFailedReportNamesTheTask(t *testing.T) {
	execution := contracts.ExecutionView{ID: "T-1", Branch: "forge/x", Model: "m", Status: contracts.ExecutionBlockedCorrectionLimit,
		Tasks: []contracts.ExecutionTaskView{
			{ID: "a", Title: "A", Status: contracts.TaskDone, Commit: "c1c1c1c1c1c1", Effort: "low"},
			{ID: "b", Title: "B", Status: contracts.TaskFailed, Round: 3, Model: "big"},
		},
		Attempts: []contracts.AttemptView{{StepID: "implement", Task: "a", Kind: "agent"}, {StepID: "tests", Task: "b", Outcome: "tests_failed"}},
	}
	md := buildReport(reportInput{Outcome: contracts.ReportFailed, Execution: execution, RunID: "R-1", Reason: "unit 2/2 (B): tests still failing", Warnings: []string{"aviso x"}})
	assert.Contains(t, md, "Falló la unidad 2/2: B. La unidad anterior queda como commit en la rama `forge/x`.")
	assert.Contains(t, md, "- Unidad 1 · Implementación")
	assert.Contains(t, md, "- Unidad 2 · Tests: tests_failed")
	assert.Contains(t, md, "### Unidad 1: A")
	assert.Contains(t, md, "- Modelo: m · esfuerzo: low")
	assert.Contains(t, md, "- Estado: failed (3 correcciones)")
	assert.Contains(t, md, "- aviso x")
}

// A plan that predates the policy, run as planned, keeps the allowed models
// and efforts; Fable (only an approved exception may use it), a model no
// longer allowed, xhigh and max are restricted with a warning.
func TestClampLegacyTasks(t *testing.T) {
	models := []string{"claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5"}
	got, warnings := clampLegacyTasks([]contracts.PlanTask{
		{ID: "a", Title: "A", Model: "claude-fable-5-1", Effort: "max"},
		{ID: "b", Title: "B", Model: "gone", Effort: "xhigh"},
		{ID: "c", Title: "C", Model: "claude-opus-5-5", Effort: "medium"},
		{ID: "d", Title: "D"},
	}, models)
	assert.Equal(t, []contracts.PlanTask{
		{ID: "a", Title: "A", Effort: "high"},
		{ID: "b", Title: "B", Effort: "high"},
		{ID: "c", Title: "C", Model: "claude-opus-5-5", Effort: "medium"},
		{ID: "d", Title: "D"},
	}, got)
	require.Len(t, warnings, 4)
	assert.Contains(t, warnings[0], `"claude-fable-5-1" no está permitido`)
	assert.Contains(t, warnings[3], `"xhigh" se limita a high`)
}

// Subtasks are cleaned like tasks, with ids unique across the whole plan; a
// task that has subtasks loses its own assessment and selection, a subtask
// loses its subtasks, and a subtask without a title is dropped. A task whose
// subtasks are all dropped is a leaf again.
func TestNormalizeTasksWithSubtasks(t *testing.T) {
	assessed := contracts.PlanTask{ID: "x", Title: "x", Assessment: &contracts.TaskAssessment{Outcome: "o"}}
	got, _, warnings := normalizeTasks([]contracts.PlanTask{
		{ID: "api", Title: "API", Assessment: assessed.Assessment, Model: "claude-opus-5-5", Complexity: "high", Subtasks: []contracts.PlanTask{
			{ID: "api", Title: "Store"},
			{ID: "http", Title: "HTTP", Subtasks: []contracts.PlanTask{{ID: "deep", Title: "Deep"}}},
			{ID: "none", Title: " "},
		}},
		{ID: "empty", Title: "Empty", Assessment: assessed.Assessment, Subtasks: []contracts.PlanTask{{Title: ""}}},
	}, nil)
	require.Len(t, got, 2)
	assert.Nil(t, got[0].Assessment)
	assert.Empty(t, got[0].Model)
	assert.Empty(t, got[0].Complexity)
	require.Len(t, got[0].Subtasks, 2)
	assert.Equal(t, "api_2", got[0].Subtasks[0].ID)
	assert.Equal(t, "http", got[0].Subtasks[1].ID)
	assert.Empty(t, got[0].Subtasks[1].Subtasks)
	assert.Empty(t, got[1].Subtasks, "all its subtasks were dropped")
	assert.NotNil(t, got[1].Assessment, "so it keeps its own assessment")
	joined := strings.Join(warnings, "\n")
	assert.Contains(t, joined, "task 1, subtask 2: its own subtasks are dropped")
	assert.Contains(t, joined, "task 1, subtask 3 dropped: no title")
}

// The .md of a subtask has its own title, goal, scope, criteria and
// decisions, and the title and goal of its task; the leaf is told apart from
// a task by its parent, which the execution task records. Nothing of the
// other tasks of the plan is in it.
func TestTaskSpecOfASubtask(t *testing.T) {
	plan := []contracts.PlanTask{
		{ID: "api", Title: "API", Goal: "serve the API", Subtasks: []contracts.PlanTask{{
			ID: "store", Title: "Store", Goal: "persist", ScopeMarkdown: "internal/store", Complexity: "low", Model: "claude-haiku-5-5",
			Assessment: &contracts.TaskAssessment{
				Outcome: "rows are saved", AcceptanceCriteria: []string{"tests pass", " "}, InScope: []string{"the store"},
				OutOfScope: []string{"the HTTP layer"}, EntryPoints: []string{"store.go"}, FixedDecisions: []string{"use pgx"},
			},
		}}},
		{ID: "docs", Title: "Docs", Goal: "document", ScopeMarkdown: "doc/"},
	}
	s := &Service{cfg: Config{PlanModels: []string{"claude-haiku-5-5"}}}
	tasks, _, _, err := s.executionTasks(contracts.PlanLeaves(plan), "claude-haiku-5-5", nil)
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	assert.Equal(t, "api", tasks[0].ParentTaskID)
	assert.Equal(t, "", tasks[1].ParentTaskID)
	assert.Equal(t, `# Store

Subtask of the task "API", whose goal is: serve the API

Goal: persist

## Scope

internal/store

## Expected outcome

rows are saved

## Acceptance criteria

- tests pass

## In scope

- the store

## Out of scope

- the HTTP layer

## Entry points

- store.go

## Decisions already taken

- use pgx`, tasks[0].Spec)
	assert.Equal(t, "# Docs\n\nGoal: document\n\n## Scope\n\ndoc/", tasks[1].Spec)
	assert.NotContains(t, tasks[0].Spec, "Docs")
}

// A runner without agile-v1 decodes the plan into the old PlanResult, which
// has "units" and no subtasks: it gets the schema in that shape, with the
// assessment on every item, and the result it returns reads as tasks.
func TestPlanSchemaForARunnerWithoutAgileV1(t *testing.T) {
	action := contracts.RunnerAction{StoryID: "I-1", Plan: &contracts.PlanSpec{OutputSchema: json.RawMessage(planSchemaBlob.content)}}
	raw, err := contracts.LegacyRunnerAction(action)
	require.NoError(t, err)
	var got struct {
		Plan struct {
			Schema struct {
				Required   []string                   `json:"required"`
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"output_schema"`
		} `json:"plan"`
	}
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Contains(t, got.Plan.Schema.Required, "units")
	assert.NotContains(t, got.Plan.Schema.Required, "tasks")
	assert.NotContains(t, got.Plan.Schema.Properties, "tasks")
	var units struct {
		Items struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(got.Plan.Schema.Properties["units"], &units))
	assert.NotContains(t, units.Items.Properties, "subtasks")
	assert.NotContains(t, units.Items.Required, "subtasks")
	assert.JSONEq(t, `{"$ref": "#/$defs/assessment"}`, string(units.Items.Properties["assessment"]))

	// The schema the new runners get is not touched.
	var current struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(planSchemaBlob.content), &current))
	assert.Contains(t, current.Properties, "tasks")
	assert.NotContains(t, current.Properties, "units")
}

// planSpecFor is the plan spec of a round, built like startRound does.
func planSpecFor(rc roundContext, resume bool) *contracts.PlanSpec {
	return (&Service{}).newPlanSpec(rc, resume, "R-1", "claude-opus-5-5", contracts.RoundModeResume, "sess")
}

// What a runner without agile-v1 is told matches its schema: the instructions
// of the planner say nothing about subtasks and call the key "units",
// whatever the round (resume or stateless) and the policy.
func TestPlanPromptForARunnerWithoutAgileV1HasNoSubtasks(t *testing.T) {
	pol := testPolicy()
	for name, rc := range map[string]roundContext{
		"policy":   {Title: "X", Round: 1, MaxRounds: 3, Policy: &pol, PolicyVersion: 1},
		"without":  {Title: "X", Round: 1, MaxRounds: 3},
		"redesign": {Title: "X", Round: 2, MaxRounds: 3, Completed: []completedTask{{ID: "a", Title: "A", Commit: "abc"}}},
	} {
		spec := planSpecFor(rc, false)
		// The prompts of the new runners do talk about subtasks.
		assert.Contains(t, spec.StatelessPrompt+spec.SystemPrompt, "subtasks", name)
		assert.Contains(t, spec.StatelessPrompt, "`tasks`", name)

		raw, err := contracts.LegacyRunnerAction(contracts.RunnerAction{StoryID: "I-1", Plan: spec})
		require.NoError(t, err)
		assert.NotContains(t, string(raw), `"legacy"`, name)
		var got struct {
			Plan contracts.PlanSpec `json:"plan"`
		}
		require.NoError(t, json.Unmarshal(raw, &got))
		for field, text := range map[string]string{
			"prompt": got.Plan.Prompt, "stateless_prompt": got.Plan.StatelessPrompt,
			"system_prompt": got.Plan.SystemPrompt, "output_schema": string(got.Plan.OutputSchema),
		} {
			assert.NotContains(t, strings.ToLower(text), "subtask", "%s of %s", field, name)
		}
		assert.Contains(t, got.Plan.StatelessPrompt, "`units`", name)
		assert.NotContains(t, got.Plan.StatelessPrompt, "`tasks`", name)
		assert.NotContains(t, got.Plan.SystemPrompt, "`tasks`", name)
		assert.Contains(t, got.Plan.SystemPrompt, "Scoring the tasks", "the rest of the prompt is kept")
	}
}

// Only the fixed instructions change for a runner without agile-v1: what the
// user wrote and the titles of the completed tasks come through as they are,
// even when they talk about subtasks or have a `tasks` code span.
func TestLegacyPlanPromptKeepsWhatTheUserWrote(t *testing.T) {
	rc := roundContext{
		Title: "X", Round: 2, MaxRounds: 3,
		Story:     "Support subtask creation in `tasks` view.\nEvery Subtask has an owner.",
		PrevPlan:  &prevPlan{Version: 1, Status: "plan_ready", Markdown: "1. Add subtasks to `tasks`\n   - wrapped subtask line"},
		History:   []answeredQ{{Round: 1, ID: "q", Text: "Do subtasks nest in `tasks`?", Selected: []string{"One subtask level"}, FreeText: "yes, `tasks` and subtasks"}},
		Notes:     []noteContext{{Round: 1, Text: "Also rename `tasks` to subtasks"}},
		Findings:  []findingContext{{PlanVersion: 1, Severity: "major", Title: "Subtask missing in `tasks`", Detail: "the subtask is lost"}},
		Completed: []completedTask{{ID: "a", Title: "Add subtask UI", Commit: "abc"}},
	}
	user := []string{
		"Support subtask creation in `tasks` view.", "Every Subtask has an owner.", "1. Add subtasks to `tasks`", "   - wrapped subtask line",
		"Do subtasks nest in `tasks`?", "One subtask level", "yes, `tasks` and subtasks", "Also rename `tasks` to subtasks",
		"Subtask missing in `tasks`", "the subtask is lost", "1. **Add subtask UI** (`a`), commit `abc`",
	}
	spec := planSpecFor(rc, false)
	for _, line := range user {
		require.Contains(t, spec.StatelessPrompt, line, "the prompt of the new runners has it")
	}
	raw, err := contracts.LegacyRunnerAction(contracts.RunnerAction{StoryID: "I-1", Plan: spec})
	require.NoError(t, err)
	var got struct {
		Plan contracts.PlanSpec `json:"plan"`
	}
	require.NoError(t, json.Unmarshal(raw, &got))
	for _, line := range user {
		assert.Contains(t, got.Plan.StatelessPrompt, line)
	}
	assert.Contains(t, got.Plan.StatelessPrompt, "keep them first in `units`")
	assert.NotContains(t, got.Plan.StatelessPrompt, "A completed subtask stays under its task")

	// The new runners get the prompts as they are, without the legacy ones.
	assert.Equal(t, spec.StatelessPrompt, statelessPrompt(rc))
}

// The first message of a round that starts a new session carries the whole
// material (the story, the repository, the previous plan) also for a runner
// without agile-v1; one that resumes the session carries only what is new.
// Both come in the old shape for that runner.
func TestLegacyPlanPromptFollowsTheResumeCondition(t *testing.T) {
	rc := roundContext{
		Title: "X", Round: 2, MaxRounds: 3, Story: "The story about subtasks.",
		PrevPlan:   &prevPlan{Version: 1, Status: "plan_ready", Markdown: "the previous plan"},
		NewAnswers: []answeredQ{{Round: 1, ID: "q", Text: "A new answer?", Selected: []string{"yes"}}},
		History:    []answeredQ{{Round: 1, ID: "q", Text: "A new answer?", Selected: []string{"yes"}}},
	}
	for name, resume := range map[string]bool{"new session": false, "resume": true} {
		spec := planSpecFor(rc, resume)
		assert.Equal(t, planPrompt(rc, resume), spec.Prompt, name)
		raw, err := contracts.LegacyRunnerAction(contracts.RunnerAction{StoryID: "I-1", Plan: spec})
		require.NoError(t, err)
		var got struct {
			Plan contracts.PlanSpec `json:"plan"`
		}
		require.NoError(t, json.Unmarshal(raw, &got))
		legacy := rc
		legacy.legacy = true
		assert.Equal(t, planPrompt(legacy, resume), got.Plan.Prompt, name)
		assert.Equal(t, statelessPrompt(legacy), got.Plan.StatelessPrompt, name)
		assert.Contains(t, got.Plan.Prompt, "A new answer?", name)
		if resume {
			assert.NotContains(t, got.Plan.Prompt, "The story about subtasks.")
			continue
		}
		assert.Contains(t, got.Plan.Prompt, "The story about subtasks.", name)
		assert.Contains(t, got.Plan.Prompt, "the previous plan", name)
		assert.Contains(t, got.Plan.Prompt, "`units`", name)
		assert.NotContains(t, got.Plan.Prompt, "`tasks`", name)
	}
}
