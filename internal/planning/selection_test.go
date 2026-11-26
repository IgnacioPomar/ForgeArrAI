package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/policy"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// planWithTasks runs the first planner round of a new idea and publishes
// out with units; it returns the idea.
func (e *env) planWithTasks(tasks []contracts.PlanTask) contracts.StoryView {
	e.t.Helper()
	story := e.story(3)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(e.t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	out.Result.Tasks = tasks
	e.publish(lease, out)
	return e.get(story.ID)
}

func (e *env) selections(storyID string, version int) []contracts.TaskSelectionView {
	e.t.Helper()
	sels, err := e.svc.TaskSelections(e.ctx, storyID, version)
	require.NoError(e.t, err)
	return sels
}

func (e *env) selectionEvents(storyID string, version int) []db.TaskSelectionEvent {
	e.t.Helper()
	evs, err := db.New(e.pool).ListTaskSelectionEvents(e.ctx, db.ListTaskSelectionEventsParams{StoryID: storyID, PlanVersion: int32(version)})
	require.NoError(e.t, err)
	return evs
}

// The server assigns model, effort and budget from the scores with the
// active policy (version 1, seeded); the complexity is derived from the
// total, risk only adds checks, and a valid plan can be approved.
func TestIngestValidScores(t *testing.T) {
	e := setup(t)
	story := e.planWithTasks([]contracts.PlanTask{
		planning.ScoredTask("docs", 0, 1, 0, 1, "R0"),
		planning.ScoredTask("store", 1, 1, 1, 1, "R2"),
		planning.ScoredTask("contract", 2, 2, 2, 1, "R3"),
	})
	plan := story.Plans[0]
	require.Len(t, plan.Tasks, 3)
	assert.Equal(t, []string{"low", "medium", "high"}, []string{plan.Tasks[0].Complexity, plan.Tasks[1].Complexity, plan.Tasks[2].Complexity})
	assert.Equal(t, "claude-sonnet-5-5", plan.Tasks[1].Model, "a copy of the selection")
	require.NotNil(t, plan.Tasks[1].Assessment)

	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 3)
	for i, want := range []struct {
		id, model, effort string
		total             int
		cost              float64
		checks            int
	}{
		{"docs", "claude-haiku-5-5", "low", 2, 1, 0},
		{"store", "claude-sonnet-5-5", "medium", 4, 3, 2},
		{"contract", "claude-opus-5-5", "high", 7, 10, 3},
	} {
		s := sels[i]
		assert.Equal(t, want.id, s.TaskID)
		assert.Equal(t, i, s.Position)
		assert.Equal(t, contracts.SelectionReady, s.Selection.Status, want.id)
		assert.Equal(t, 1, s.Selection.PolicyVersion)
		assert.Equal(t, want.total, s.Selection.Total)
		assert.Equal(t, want.model, s.Selection.Model)
		assert.Equal(t, want.effort, s.Selection.Effort)
		assert.Equal(t, want.cost, s.Selection.Budget.MaxCostUSD)
		assert.Len(t, s.Selection.RequiredChecks, want.checks)
		assert.Nil(t, s.ProposedIgnored)
		require.NotNil(t, s.Assessment)
	}
	assert.Equal(t, "revisar división", sels[2].Selection.Band.Warn)

	evs := e.selectionEvents(story.ID, 1)
	require.Len(t, evs, 3)
	assert.Equal(t, "assessed", evs[0].Kind)
	assert.Equal(t, "planner", evs[0].Author)

	assert.Empty(t, story.Reviews, "no findings of the policy")
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
}

// Invalid or missing scores leave the unit invalid or unscored and go back
// to the planner as findings, already sent to the next round; they block
// the approval of the plan version meanwhile.
func TestIngestInvalidScoresBecomeFindings(t *testing.T) {
	e := setup(t)
	outOfRange := planning.ScoredTask("range", 3, 0, 0, 0, "R0")
	null := planning.ScoredTask("null", 1, 1, 1, 1, "R1")
	null.Assessment.Scores.Coupling.Points = nil
	noReason := planning.ScoredTask("reason", 1, 1, 1, 1, "R1")
	noReason.Assessment.Scores.Verification.Reason = ""
	none := contracts.PlanTask{ID: "none", Title: "No assessment", Goal: "g"}
	story := e.planWithTasks([]contracts.PlanTask{planning.ScoredTask("ok", 0, 0, 0, 0, "R0"), outOfRange, null, noReason, none})

	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 5)
	status := map[string]string{}
	for _, s := range sels {
		status[s.TaskID] = s.Selection.Status
	}
	assert.Equal(t, map[string]string{
		"ok": contracts.SelectionReady, "range": contracts.SelectionInvalid, "null": contracts.SelectionUnscored,
		"reason": contracts.SelectionInvalid, "none": contracts.SelectionUnscored,
	}, status)
	assert.Nil(t, sels[4].Assessment)
	assert.Contains(t, sels[1].Selection.Problems[0], "out of 0..2")
	plan := story.Plans[0]
	assert.Equal(t, "", plan.Tasks[1].Model, "an invalid unit gets no model")
	assert.Equal(t, "", plan.Tasks[1].Complexity)
	assert.Equal(t, "", plan.Tasks[3].Complexity, "invalid scores give no complexity")

	require.Len(t, story.Reviews, 1)
	rev := story.Reviews[0]
	assert.Equal(t, "policy", rev.Source)
	assert.Equal(t, 1, rev.PlanVersion)
	require.Len(t, rev.Findings, 4)
	for _, f := range rev.Findings {
		assert.Equal(t, contracts.TriageSentToPlanner, f.Triage)
		assert.Equal(t, "major", f.Severity)
		assert.Nil(t, f.SentInRound)
	}
	assert.Equal(t, "units/range", rev.Findings[0].PlanSection)
	assert.Contains(t, rev.Findings[1].Title, "sin puntuar")

	err := e.svc.Approve(e.ctx, story.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "4 findings")

	// The next round carries them to the planner.
	_, err = e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	_, action := e.claim(contracts.KindPlan)
	assert.Contains(t, action.Plan.Prompt, `Unidad "range": puntuación no válida`)
	assert.Contains(t, action.Plan.Prompt, "the planner delivered no assessment")
}

// A model or effort proposed by the planner is never read: the policy
// assigns them and the proposal is kept for the audit.
func TestIngestIgnoresProposedModel(t *testing.T) {
	e := setup(t)
	u := planning.ScoredTask("cheap", 0, 1, 0, 0, "R0")
	u.Model, u.Effort, u.Complexity = "claude-fable-5-1", "max", "high"
	story := e.planWithTasks([]contracts.PlanTask{u})

	task := story.Plans[0].Tasks[0]
	assert.Equal(t, "claude-haiku-5-5", task.Model)
	assert.Equal(t, "low", task.Effort)
	assert.Equal(t, "low", task.Complexity)
	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 1)
	assert.Equal(t, contracts.SelectionReady, sels[0].Selection.Status)
	assert.Equal(t, "claude-haiku-5-5", sels[0].Selection.Model)
	assert.Equal(t, &contracts.ProposedSelection{Model: "claude-fable-5-1", Effort: "max"}, sels[0].ProposedIgnored)

	evs := e.selectionEvents(story.ID, 1)
	require.Len(t, evs, 1)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(evs[0].Payload, &payload))
	assert.Equal(t, map[string]any{"model": "claude-fable-5-1", "effort": "max"}, payload["proposed_ignored"])
}

// An allowed exception request leaves the unit waiting for a person, with
// no model yet; one the policy does not allow makes it invalid and goes
// back to the planner.
func TestIngestExceptionRequest(t *testing.T) {
	e := setup(t)
	asked := planning.ScoredTask("hard", 2, 2, 1, 1, "R2")
	asked.Assessment.ExceptionRequest = &contracts.ExceptionRequest{
		Model: "claude-fable-5-1", Effort: "xhigh", Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "r", ExtraBudgetUSD: 5,
	}
	bad := planning.ScoredTask("bad", 1, 1, 1, 1, "R1")
	bad.Assessment.ExceptionRequest = &contracts.ExceptionRequest{Model: "claude-haiku-5-5", Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "r"}
	story := e.planWithTasks([]contracts.PlanTask{asked, bad})

	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 2)
	pending := sels[0].Selection
	assert.Equal(t, contracts.SelectionExceptionPending, pending.Status)
	require.NotNil(t, pending.Exception)
	assert.Equal(t, "claude-fable-5-1", pending.Exception.Request.Model)
	assert.Nil(t, pending.Exception.Decision)
	assert.Equal(t, "", story.Plans[0].Tasks[0].Model, "no model until a person decides")
	assert.Equal(t, "medium", story.Plans[0].Tasks[0].Complexity)

	assert.Equal(t, contracts.SelectionInvalid, sels[1].Selection.Status)
	require.Len(t, story.Reviews, 1)
	require.Len(t, story.Reviews[0].Findings, 1, "only the invalid exception is a finding")
	assert.Equal(t, "units/bad", story.Reviews[0].Findings[0].PlanSection)
}

// When the active policy does not require approval, the exception is
// approved on its behalf and audited; the selection uses the version active
// when the plan arrived.
func TestIngestExceptionWithoutApprovalUsesActivePolicy(t *testing.T) {
	e := setup(t)
	pols := policy.New(e.pool, []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, time.Now, nil)
	active, err := pols.Active(e.ctx)
	require.NoError(t, err)
	p := active.Policy
	p.Exceptions.RequireApproval = false
	_, err = pols.SaveDraft(e.ctx, p, "ana")
	require.NoError(t, err)
	_, err = pols.Publish(e.ctx, "ana")
	require.NoError(t, err)

	u := planning.ScoredTask("hard", 1, 1, 1, 1, "R1")
	u.Assessment.ExceptionRequest = &contracts.ExceptionRequest{Effort: "xhigh", Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "r"}
	story := e.planWithTasks([]contracts.PlanTask{u})

	sel := e.selections(story.ID, 1)[0].Selection
	assert.Equal(t, 2, sel.PolicyVersion)
	assert.Equal(t, contracts.SelectionReady, sel.Status)
	assert.Equal(t, "claude-sonnet-5-5", sel.Model)
	assert.Equal(t, "xhigh", sel.Effort)
	require.NotNil(t, sel.Exception.Decision)
	assert.Equal(t, policy.AutoApprover, sel.Exception.Decision.Approver)
	assert.Equal(t, "xhigh", story.Plans[0].Tasks[0].Effort)

	evs := e.selectionEvents(story.ID, 1)
	require.Len(t, evs, 2)
	assert.Equal(t, "exception_decided", evs[1].Kind)
	assert.Equal(t, policy.AutoApprover, evs[1].Author)
}

// A planner output in the old format (model, effort and complexity, no
// assessment) does not fail the round: its proposal is ignored and the
// units stay unscored.
func TestIngestOldFormatOutput(t *testing.T) {
	e := setup(t)
	story := e.story(3)
	_, err := e.svc.StartRound(e.ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanReady)
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	doc["result"].(map[string]any)["units"] = []map[string]any{{
		"id": "sub", "title": "Add Sub", "goal": "g", "scope_md": "s",
		"complexity": "low", "complexity_reason": "trivial", "model": "claude-opus-5-5", "effort": "high",
	}}
	e.publish(lease, doc)

	view := e.get(story.ID)
	require.Len(t, view.Plans, 1)
	task := view.Plans[0].Tasks[0]
	assert.Equal(t, "", task.Model)
	assert.Equal(t, "", task.Effort)
	assert.Equal(t, "", task.Complexity)
	sels := e.selections(story.ID, 1)
	require.Len(t, sels, 1)
	assert.Equal(t, contracts.SelectionUnscored, sels[0].Selection.Status)
	assert.Equal(t, &contracts.ProposedSelection{Model: "claude-opus-5-5", Effort: "high"}, sels[0].ProposedIgnored)
	require.Len(t, view.Reviews, 1)
	assert.Equal(t, "policy", view.Reviews[0].Source)
}

// Deleting an idea removes its unit selections and their audit.
func TestDeleteStoryRemovesSelections(t *testing.T) {
	e := setup(t)
	story := e.planWithTasks([]contracts.PlanTask{planning.ScoredTask("a", 0, 0, 0, 0, "R0"), {ID: "b", Title: "B"}})
	_, err := e.svc.CancelStory(e.ctx, story.ID)
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteStory(e.ctx, story.ID))
	assert.Empty(t, e.selections(story.ID, 1))
	assert.Empty(t, e.selectionEvents(story.ID, 1))
}

// Approval reads the stored status of the selections, not the triage of
// their findings: triaging the policy findings away does not let a plan
// with unscored or invalid units through.
func TestApproveRefusesTasksWithoutRunnableSelection(t *testing.T) {
	e := setup(t)
	null := planning.ScoredTask("null", 1, 1, 1, 1, "R1")
	null.Assessment.Scores.Coupling.Points = nil
	story := e.planWithTasks([]contracts.PlanTask{planning.ScoredTask("ok", 0, 0, 0, 0, "R0"), null, planning.ScoredTask("range", 3, 0, 0, 0, "R0")})
	require.Len(t, story.Reviews, 1)
	for _, f := range story.Reviews[0].Findings {
		require.NoError(t, e.svc.TriageFinding(e.ctx, f.ID, contracts.TriageRequest{Decision: contracts.TriageRejected}))
	}
	err := e.svc.Approve(e.ctx, story.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "null (unscored), range (invalid)")
	assert.NotEqual(t, contracts.StoryApproved, e.get(story.ID).Status)
}

// A unit waiting for the decision on its exception creates no finding but
// still blocks the approval.
func TestApproveRefusesPendingException(t *testing.T) {
	e := setup(t)
	asked := planning.ScoredTask("hard", 2, 2, 1, 1, "R2")
	asked.Assessment.ExceptionRequest = &contracts.ExceptionRequest{Model: "claude-fable-5-1", Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "r"}
	story := e.planWithTasks([]contracts.PlanTask{asked})
	assert.Empty(t, story.Reviews)
	err := e.svc.Approve(e.ctx, story.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "hard (exception_pending)")
}

// Execute checks the stored selections again: a unit that is not ready (for
// instance an exception reopened after the approval) never runs with the
// model of the execution.
func TestExecuteRefusesTasksWithoutRunnableSelection(t *testing.T) {
	e := setupImpl(t)
	story := e.planWithTasks(planning.ScoredTasks("a", "b"))
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	_, err := e.pool.Exec(e.ctx, `UPDATE task_selections SET status = 'exception_pending' WHERE story_id = $1 AND task_id = 'b'`, story.ID)
	require.NoError(t, err)
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "b (exception_pending)")
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)
}

// predatePolicy turns a plan version into one stored before the selection
// policy existed (migration 00020): no policy version and no selections,
// and no findings of the policy.
func (e *env) predatePolicy(storyID string, version int) {
	e.t.Helper()
	for _, stmt := range []string{
		`DELETE FROM findings WHERE review_id IN (SELECT v.id FROM reviews v JOIN runs r ON r.id = v.run_id WHERE v.story_id = $1 AND v.plan_version = $2 AND r.kind = 'plan')`,
		`DELETE FROM reviews v USING runs r WHERE r.id = v.run_id AND v.story_id = $1 AND v.plan_version = $2 AND r.kind = 'plan'`,
		`DELETE FROM task_selection_events WHERE story_id = $1 AND plan_version = $2`,
		`DELETE FROM task_selections WHERE story_id = $1 AND plan_version = $2`,
		`UPDATE plan_versions SET selection_policy_version = NULL WHERE story_id = $1 AND version = $2`,
	} {
		_, err := e.pool.Exec(e.ctx, stmt, storyID, version)
		require.NoError(e.t, err)
	}
}

func (e *env) setSelectionStatus(storyID, taskID, status string) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, `UPDATE task_selections SET status = $3 WHERE story_id = $1 AND task_id = $2`, storyID, taskID, status)
	require.NoError(e.t, err)
}

// A plan version assessed under the policy records the policy version, even
// without units. A ready plan without units goes back to the planner as a
// policy finding; even with that finding triaged away it can neither be
// approved nor executed, since it would run as one implicit unit outside the
// policy.
func TestPolicyPlanWithoutTasksIsRefused(t *testing.T) {
	e := setupImpl(t)
	story := e.planWithTasks(nil)
	assessedWith, err := db.New(e.pool).GetPlanSelectionPolicyVersion(e.ctx, db.GetPlanSelectionPolicyVersionParams{StoryID: story.ID, Version: 1})
	require.NoError(t, err)
	require.NotNil(t, assessedWith)
	assert.EqualValues(t, 1, *assessedWith)
	assert.Empty(t, e.selections(story.ID, 1))

	require.Len(t, story.Reviews, 1)
	assert.Equal(t, "policy", story.Reviews[0].Source)
	require.Len(t, story.Reviews[0].Findings, 1)
	f := story.Reviews[0].Findings[0]
	assert.Equal(t, "policy_units", f.Key)
	assert.Equal(t, "units/", f.PlanSection)
	assert.Equal(t, contracts.TriageSentToPlanner, f.Triage)
	err = e.svc.Approve(e.ctx, story.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "1 findings")

	require.NoError(t, e.svc.TriageFinding(e.ctx, f.ID, contracts.TriageRequest{Decision: contracts.TriageRejected}))
	err = e.svc.Approve(e.ctx, story.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "no units of development the selection policy could assess")

	// Approved through a path that skipped the check, Execute still refuses.
	e.predatePolicy(story.ID, 1)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	_, err = e.pool.Exec(e.ctx, `UPDATE plan_versions SET selection_policy_version = 1 WHERE story_id = $1`, story.ID)
	require.NoError(t, err)
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "no units of development")
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)

	// A plan still waiting for answers gets no such finding.
	draft := e.story(3)
	_, err = e.svc.StartRound(e.ctx, draft.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, _ := e.claim(contracts.KindPlan)
	out := planOutput("s1", contracts.PlanNeedsAnswers, cliQuestion)
	out.Result.Tasks = nil
	e.publish(lease, out)
	assert.Empty(t, e.get(draft.ID).Reviews)
}

// publishLegacyMode publishes a new version of the policy with the legacy
// rule for plans that predate it.
func (e *env) publishLegacyMode(mode string) {
	e.t.Helper()
	pols := policy.New(e.pool, []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, time.Now, nil)
	active, err := pols.Active(e.ctx)
	require.NoError(e.t, err)
	p := active.Policy
	p.Legacy = mode
	_, err = pols.SaveDraft(e.ctx, p, "ana")
	require.NoError(e.t, err)
	_, err = pols.Publish(e.ctx, "ana")
	require.NoError(e.t, err)
}

// legacyPlan turns plan version 1 of an idea into one stored before the
// policy whose units carry the model and effort the planner chose.
func (e *env) legacyPlan(storyID string, tasks []contracts.PlanTask) {
	e.t.Helper()
	e.predatePolicy(storyID, 1)
	raw, err := json.Marshal(tasks)
	require.NoError(e.t, err)
	_, err = e.pool.Exec(e.ctx, `UPDATE plan_versions SET tasks = $2 WHERE story_id = $1 AND version = 1`, storyID, raw)
	require.NoError(e.t, err)
}

// Compatibility under the default policy (legacy: require_scoring): a plan
// version stored before the policy whose units are not scored can neither
// be approved nor executed until it is scored or planned again. A plan of
// that time without units keeps running as one implicit unit (approvedStory).
func TestPlanThatPredatesThePolicyRequiresScoring(t *testing.T) {
	e := setupImpl(t)
	story := e.planWithTasks(planning.ScoredTasks("a", "b"))
	e.legacyPlan(story.ID, []contracts.PlanTask{
		{ID: "a", Title: "A", Model: "claude-haiku-5-5", Effort: "low"},
		{ID: "b", Title: "B", Model: "claude-opus-5-5", Effort: "high"},
	})
	assert.Empty(t, e.selections(story.ID, 1))
	err := e.svc.Approve(e.ctx, story.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "predates the selection policy")
	assert.Contains(t, err.Error(), "score them in the UI or plan again")

	// Approved while the policy let it run as planned, it is refused again
	// once the policy requires scoring.
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	e.publishLegacyMode(contracts.LegacyRequireScoring)
	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "predates the selection policy")
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)
}

// Compatibility with legacy: run_as_planned: a plan version stored before
// the policy runs with the model and effort of its units, restricted to the
// allowed models and without xhigh or max.
func TestPlanThatPredatesThePolicyRunsAsPlanned(t *testing.T) {
	e := setupImpl(t)
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	story := e.planWithTasks(planning.ScoredTasks("a", "b", "c"))
	e.legacyPlan(story.ID, []contracts.PlanTask{
		{ID: "a", Title: "A", Model: "claude-opus-5-5", Effort: "xhigh"},
		{ID: "b", Title: "B", Model: "gone-model", Effort: "max"},
		{ID: "c", Title: "C", Model: "claude-haiku-5-5", Effort: "low"},
	})
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...), nil)
	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 3)
	got := [][2]string{}
	for _, u := range execution.Tasks {
		got = append(got, [2]string{u.Model, u.Effort})
	}
	assert.Equal(t, [][2]string{
		{"claude-opus-5-5", "high"},
		{"claude-haiku-5-5", "high"},
		{"claude-haiku-5-5", "low"},
	}, got)
}

// A legacy selection runs; a rejected exception blocks like a pending one.
func TestLegacySelectionPassesAndRejectedExceptionBlocks(t *testing.T) {
	e := setupImpl(t)
	story := e.planWithTasks(planning.ScoredTasks("a", "b"))
	e.setSelectionStatus(story.ID, "b", contracts.SelectionExceptionRejected)
	err := e.svc.Approve(e.ctx, story.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "b (exception_rejected)")

	e.setSelectionStatus(story.ID, "b", contracts.SelectionLegacy)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 2)
}

// Under run_as_planned, a legacy unit whose model is cleared (Fable) or
// missing never falls back to Fable as the model of the execution: Fable is
// only allowed as an approved exception, which a legacy unit cannot have.
func TestPlanThatPredatesThePolicyNeverFallsBackToFable(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5")
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	story := e.planWithTasks(planning.ScoredTasks("a", "b", "c"))
	e.legacyPlan(story.ID, []contracts.PlanTask{
		{ID: "a", Title: "A", Model: "claude-fable-5-1", Effort: "high"},
		{ID: "b", Title: "B", Effort: "low"},
		{ID: "c", Title: "C", Model: "claude-haiku-5-5", Effort: "low"},
	})
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))

	_, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-fable-5-1"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "only allowed as an approved exception")
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)

	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 3)
	for _, u := range execution.Tasks {
		assert.Equal(t, "claude-haiku-5-5", u.Model, u.ID)
	}
}

// A plan that predates the policy without units runs as one implicit unit
// with the model of the execution: that model is never Fable, whatever the
// legacy rule of the policy.
func TestUnitlessPlanThatPredatesThePolicyNeverRunsOnFable(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5")
	story := e.planWithTasks(nil)
	e.predatePolicy(story.ID, 1)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))

	_, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-fable-5-1"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "only allowed as an approved exception")
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)

	execution := e.execute(story.ID)
	assert.Empty(t, execution.Tasks, "one implicit unit")
	assert.Equal(t, contracts.StoryImplementing, e.get(story.ID).Status)
	assert.Equal(t, "claude-haiku-5-5", e.get(story.ID).ExecutionModel)
}

// A unit of a plan of the policy never falls back to the model of the
// execution: when the server no longer allows the band model, Execute
// refuses, even with Fable as the model of the execution.
func TestPolicyTaskWithAModelNoLongerAllowedIsRefused(t *testing.T) {
	// sonnet (band 3-4) is not among the allowed models of this server.
	e := setupImpl(t, "claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5")
	story := e.planWithTasks([]contracts.PlanTask{planning.ScoredTask("cheap", 0, 0, 0, 0, "R0"), planning.ScoredTask("mid", 1, 1, 1, 0, "R1")})
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	for _, model := range []string{"claude-fable-5-1", "claude-haiku-5-5"} {
		_, err := e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: model})
		require.ErrorIs(t, err, planning.ErrConflict, model)
		assert.Contains(t, err.Error(), `mid ("claude-sonnet-5-5")`)
	}
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)
}

// An exception approved on behalf of the policy (require_approval false)
// for a model the server does not allow is not swapped for the model of the
// execution either.
func TestPolicyTaskWithAnExceptionModelNotAllowedIsRefused(t *testing.T) {
	e := setupImpl(t)
	pols := policy.New(e.pool, []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, time.Now, nil)
	active, err := pols.Active(e.ctx)
	require.NoError(t, err)
	p := active.Policy
	p.Exceptions.RequireApproval = false
	_, err = pols.SaveDraft(e.ctx, p, "ana")
	require.NoError(t, err)
	_, err = pols.Publish(e.ctx, "ana")
	require.NoError(t, err)

	u := planning.ScoredTask("hard", 0, 0, 0, 0, "R0")
	u.Assessment.ExceptionRequest = &contracts.ExceptionRequest{Model: "claude-fable-5-1", Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "r"}
	story := e.planWithTasks([]contracts.PlanTask{u})
	sel := e.selections(story.ID, 1)[0].Selection
	require.Equal(t, contracts.SelectionReady, sel.Status)
	require.Equal(t, "claude-fable-5-1", sel.Model)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))

	_, err = e.svc.Execute(e.ctx, story.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), `hard ("claude-fable-5-1")`)
	assert.Equal(t, contracts.StoryApproved, e.get(story.ID).Status)
}
