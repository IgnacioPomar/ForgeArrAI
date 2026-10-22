package planning_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/policy"
	"dor/pkg/contracts"
)

// publishPolicy publishes a new version of the policy, the active one
// changed by edit.
func (e *env) publishPolicy(edit func(p *contracts.SelectionPolicy)) int {
	e.t.Helper()
	pols := policy.New(e.pool, []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}, time.Now, nil)
	active, err := pols.Active(e.ctx)
	require.NoError(e.t, err)
	p := active.Policy
	edit(&p)
	_, err = pols.SaveDraft(e.ctx, p, "ana")
	require.NoError(e.t, err)
	v, err := pols.Publish(e.ctx, "ana")
	require.NoError(e.t, err)
	return v.Version
}

// Executing a plan pins in every unit of the task the effective selection:
// policy version, scores with their edits, total, model, effort, budget,
// delegation, risk and its checks, the exception with its approver, the
// budget settings of the policy and the model the planner proposed, which
// was ignored. The agent runs with the model and effort of the snapshot.
func TestExecutePinsTheSelectionSnapshot(t *testing.T) {
	e := setupImpl(t)
	easy := planning.ScoredTask("a", 0, 0, 0, 0, "R0")
	easy.Model, easy.Effort = "claude-opus-5-5", "max"
	story := e.planWithTasks([]contracts.PlanTask{easy, exceptionTask("claude-opus-5-5", "xhigh")})
	_, err := e.editScores(story.ID, "a", "más incertidumbre", contracts.ScoreChange{Factor: contracts.FactorUncertainty, Points: 1})
	require.NoError(t, err)
	_, err = e.svc.DecideTaskException(e.ctx, story.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
	require.NoError(t, err)
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	withOpus := append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...)
	e.svc.RunnerSeen(e.ctx, "runner-1", withOpus, nil)
	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 2)

	a := execution.Tasks[0]
	assert.Equal(t, "claude-haiku-5-5", a.Model)
	assert.Equal(t, "low", a.Effort)
	assert.False(t, a.Legacy)
	require.NotNil(t, a.Selection)
	sel := a.Selection
	assert.Equal(t, 1, sel.PolicyVersion)
	assert.Equal(t, contracts.SelectionReady, sel.Status)
	assert.Equal(t, 1, sel.Total)
	assert.Equal(t, "claude-haiku-5-5", sel.Model)
	assert.Equal(t, "low", sel.Effort)
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 1, MaxMinutes: 20}, sel.Budget)
	assert.False(t, sel.Delegation.AllowSubagents)
	assert.True(t, sel.Delegation.SharedBudget)
	assert.Equal(t, []contracts.ScoreEdit{{Factor: contracts.FactorUncertainty, Points: 1, Reason: "más incertidumbre", Author: "ana"}}, sel.Edits)
	assert.Equal(t, "más incertidumbre", sel.Scores.Uncertainty.Reason)
	assert.Equal(t, "reason a", sel.Scores.Coupling.Reason)
	assert.True(t, sel.BudgetEnforce)
	assert.Equal(t, []float64{0.5, 0.8, 1}, sel.Thresholds)
	assert.Equal(t, "low", sel.Complexity)
	assert.Empty(t, sel.RequiredChecks)
	assert.JSONEq(t, `{"model": "claude-opus-5-5", "effort": "max"}`, string(sel.ProposedIgnored))

	hard := execution.Tasks[1]
	assert.Equal(t, "claude-opus-5-5", hard.Model)
	assert.Equal(t, "xhigh", hard.Effort)
	sel = hard.Selection
	require.NotNil(t, sel)
	assert.Equal(t, 6, sel.Total)
	assert.Equal(t, "medium", sel.Complexity)
	assert.Equal(t, 10.0, sel.Budget.MaxCostUSD, "the band's budget plus the extra of the exception")
	assert.Equal(t, "R2", sel.Risk.Level)
	assert.Equal(t, []string{"independent_review", "negative_tests"}, sel.RequiredChecks)
	require.NotNil(t, sel.Exception)
	assert.Equal(t, &contracts.ExceptionDecision{Approved: true, Approver: "bea", Reason: "ok"}, sel.Exception.Decision)
	assert.Empty(t, sel.ProposedIgnored)

	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", withOpus)
	require.NoError(t, err)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(lease.Payload, &action))
	assert.Equal(t, "claude-haiku-5-5", action.Agent.Model)
	assert.Equal(t, "low", action.Agent.Effort)
}

// Publishing version 2 of the policy while a task runs changes nothing in
// the task: its snapshot and what its agents run with stay those of version
// 1. The next execution runs with version 2: a plan assessed after the
// publication, and also one approved before it, whose selection is computed
// again from its scores with version 2 (recording the version it was
// assessed with).
func TestPublishingAPolicyVersionDoesNotChangeARunningExecution(t *testing.T) {
	e := setupImpl(t)
	running := e.planWithTasks(planning.ScoredTasks("a"))
	require.NoError(t, e.svc.Approve(e.ctx, running.ID, 1))
	approved := e.planWithTasks(planning.ScoredTasks("a"))
	require.NoError(t, e.svc.Approve(e.ctx, approved.ID, 1))
	execution := e.execute(running.ID)
	require.Equal(t, 1, execution.Tasks[0].Selection.PolicyVersion)

	v2 := e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Bands[0].Effort = "medium"
		p.Bands[0].Budget = contracts.TaskBudget{MaxCostUSD: 2, MaxMinutes: 30}
		p.Budget.Thresholds = []float64{0.9, 1}
	})
	require.Equal(t, 2, v2)

	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, execution.Tasks[0].Selection, got.Tasks[0].Selection, "the snapshot is not touched")
	assert.Equal(t, "low", got.Tasks[0].Effort)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(e.claimAgent().Payload, &action))
	assert.Equal(t, "low", action.Agent.Effort, "the running task keeps version 1")

	next := e.planWithTasks(planning.ScoredTasks("a"))
	assert.Equal(t, 2, e.selections(next.ID, 1)[0].Selection.PolicyVersion)
	require.NoError(t, e.svc.Approve(e.ctx, next.ID, 1))
	sel := e.execute(next.ID).Tasks[0].Selection
	require.NotNil(t, sel)
	assert.Equal(t, 2, sel.PolicyVersion)
	assert.Zero(t, sel.AssessedPolicyVersion, "assessed with the active version")
	assert.Equal(t, "medium", sel.Effort)
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 2, MaxMinutes: 30}, sel.Budget)
	assert.Equal(t, []float64{0.9, 1}, sel.Thresholds)

	sel = e.execute(approved.ID).Tasks[0].Selection
	require.NotNil(t, sel)
	assert.Equal(t, 2, sel.PolicyVersion, "the execution uses the active version")
	assert.Equal(t, 1, sel.AssessedPolicyVersion)
	assert.Equal(t, "medium", sel.Effort)
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 2, MaxMinutes: 30}, sel.Budget)
	assert.Equal(t, []float64{0.9, 1}, sel.Thresholds)
	assert.Equal(t, "reason a", sel.Scores.Uncertainty.Reason, "the stored scores")
}

// A plan that predates the policy run as planned gets a legacy snapshot per
// unit: the model and effort it runs with, the version of the policy that
// let it run, no budget cut, and what the restrictions dropped as an ignored
// proposal.
func TestPlanThatPredatesThePolicyGetsLegacySnapshots(t *testing.T) {
	e := setupImpl(t)
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	story := e.planWithTasks(planning.ScoredTasks("a", "b"))
	e.legacyPlan(story.ID, []contracts.PlanTask{
		{ID: "a", Title: "A", Model: "claude-opus-5-5", Effort: "xhigh"},
		{ID: "b", Title: "B", Model: "claude-haiku-5-5", Effort: "low"},
	})
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...), nil)
	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 2)
	for _, u := range execution.Tasks {
		assert.True(t, u.Legacy, u.ID)
		require.NotNil(t, u.Selection, u.ID)
		assert.True(t, u.Selection.Legacy)
		assert.Equal(t, contracts.SelectionLegacy, u.Selection.Status)
		assert.Equal(t, 2, u.Selection.PolicyVersion)
		assert.False(t, u.Selection.BudgetEnforce)
		assert.Equal(t, u.Model, u.Selection.Model)
		assert.Equal(t, u.Effort, u.Selection.Effort)
		assert.Empty(t, contracts.RequiredCapabilities(u.Selection))
	}
	assert.Equal(t, "high", execution.Tasks[0].Effort)
	assert.JSONEq(t, `{"model": "claude-opus-5-5", "effort": "xhigh"}`, string(execution.Tasks[0].Selection.ProposedIgnored))
	assert.Empty(t, execution.Tasks[1].Selection.ProposedIgnored)
}

// setStoredStatus changes the status of a stored unit selection, in its row
// and in its content.
func (e *env) setStoredStatus(storyID, taskID, status string) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, `UPDATE task_selections SET status = $3, selection = jsonb_set(selection, '{status}', to_jsonb($3::text))
		WHERE story_id = $1 AND task_id = $2`, storyID, taskID, status)
	require.NoError(e.t, err)
}

// An approved plan executed after a new policy version is selected again
// with it, from its stored scores: an exception a person approved still
// applies while the new version allows it; a unit the new version leaves
// without a runnable selection refuses the execution (the exception it no
// longer allows, an approval made on behalf of a policy that now requires a
// person, a legacy unit no longer allowed to run as planned). The idea
// stays approved.
func TestApprovedPlanIsSelectedAgainWithTheActiveVersion(t *testing.T) {
	e := setupImpl(t)
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...), nil)
	withException := func() contracts.StoryView {
		story := e.planWithTasks([]contracts.PlanTask{planning.ScoredTask("a", 0, 0, 0, 0, "R0"), exceptionTask("claude-opus-5-5", "xhigh")})
		_, err := e.svc.DecideTaskException(e.ctx, story.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
		require.NoError(t, err)
		require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
		return story
	}
	keep, drop := withException(), withException()
	legacy := e.planWithTasks(planning.ScoredTasks("a", "b"))
	e.setStoredStatus(legacy.ID, "b", contracts.SelectionLegacy)
	require.NoError(t, e.svc.Approve(e.ctx, legacy.ID, 1))

	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Bands[3].Warn = "divide" })
	execution := e.execute(keep.ID)
	hard := execution.Tasks[1].Selection
	require.NotNil(t, hard)
	assert.Equal(t, 2, hard.PolicyVersion)
	assert.Equal(t, 1, hard.AssessedPolicyVersion)
	assert.Equal(t, "claude-opus-5-5", hard.Model)
	assert.Equal(t, "xhigh", hard.Effort)
	assert.Equal(t, 10.0, hard.Budget.MaxCostUSD)
	assert.Equal(t, "bea", hard.Exception.Decision.Approver)

	_, err := e.svc.Execute(e.ctx, legacy.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "b (unscored)")
	assert.Contains(t, err.Error(), "requires scoring (legacy: require_scoring)")
	assert.Equal(t, contracts.StoryApproved, e.get(legacy.ID).Status)

	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Exceptions.Models = []string{"claude-fable-5-1"} })
	_, err = e.svc.Execute(e.ctx, drop.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "hard (invalid")
	assert.Contains(t, err.Error(), "active selection policy v3")
	assert.Equal(t, contracts.StoryApproved, e.get(drop.ID).Status)

	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Exceptions.Models = []string{"claude-opus-5-5", "claude-fable-5-1"}
		p.Exceptions.RequireApproval = false
	})
	auto := e.planWithTasks([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	require.Equal(t, policy.AutoApprover, e.selections(auto.ID, 1)[0].Selection.Exception.Decision.Approver)
	require.NoError(t, e.svc.Approve(e.ctx, auto.ID, 1))
	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Exceptions.RequireApproval = true })
	_, err = e.svc.Execute(e.ctx, auto.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "hard (exception_pending)")
}

// A unit blocked under the version its plan was assessed with is unblocked
// by a later version without planning again, and what the view shows, what
// a person decides and approves and what runs are the same selection: an
// exception pending under v1 is approved on behalf of v2 (which no longer
// requires approval); an exception v1 does not allow (invalid) is pending
// under v3, which allows it, and a person decides it.
func TestALaterPolicyVersionUnblocksAPlanBeforeItRuns(t *testing.T) {
	e := setupImpl(t)
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...), nil)
	pending := e.planWithTasks([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	require.Equal(t, contracts.SelectionExceptionPending, e.selections(pending.ID, 1)[0].Selection.Status)
	require.ErrorIs(t, e.svc.Approve(e.ctx, pending.ID, 1), planning.ErrConflict)

	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Exceptions.RequireApproval = false })
	view := e.selections(pending.ID, 1)[0]
	assert.Equal(t, contracts.SelectionReady, view.Selection.Status, "the view shows the selection of the active version")
	assert.Equal(t, 2, view.Selection.PolicyVersion)
	assert.Equal(t, 1, view.AssessedPolicyVersion)
	assert.Equal(t, "claude-opus-5-5", view.Selection.Model)
	require.NoError(t, e.svc.Approve(e.ctx, pending.ID, 1))
	execution := e.execute(pending.ID)
	sel := execution.Tasks[0].Selection
	require.NotNil(t, sel)
	assert.Equal(t, contracts.SelectionReady, sel.Status)
	assert.Equal(t, "claude-opus-5-5", sel.Model)
	assert.Equal(t, "xhigh", sel.Effort)
	assert.Equal(t, policy.AutoApprover, sel.Exception.Decision.Approver)
	assert.Equal(t, 2, sel.PolicyVersion)
	assert.Equal(t, 1, sel.AssessedPolicyVersion)

	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Exceptions.RequireApproval = true
		p.Exceptions.Models = []string{"claude-fable-5-1"}
	})
	invalid := e.planWithTasks([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	require.Equal(t, contracts.SelectionInvalid, e.selections(invalid.ID, 1)[0].Selection.Status)
	_, err := e.svc.DecideTaskException(e.ctx, invalid.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
	require.ErrorIs(t, err, planning.ErrConflict, "nothing pending under v3")

	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Exceptions.Models = []string{"claude-opus-5-5", "claude-fable-5-1"}
	})
	require.Equal(t, contracts.SelectionExceptionPending, e.selections(invalid.ID, 1)[0].Selection.Status)
	v, err := e.svc.DecideTaskException(e.ctx, invalid.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, 4, v.Selection.PolicyVersion, "stored with the active version")
	// The finding the invalid unit raised under v3 is triaged by a person.
	reviews := e.get(invalid.ID).Reviews
	require.Len(t, reviews, 1)
	for _, f := range reviews[0].Findings {
		require.NoError(t, e.svc.TriageFinding(e.ctx, f.ID, contracts.TriageRequest{Decision: contracts.TriageRejected, Note: "v4 allows the exception"}))
	}
	require.NoError(t, e.svc.Approve(e.ctx, invalid.ID, 1))
	sel = e.execute(invalid.ID).Tasks[0].Selection
	require.NotNil(t, sel)
	assert.Equal(t, 4, sel.PolicyVersion)
	assert.Zero(t, sel.AssessedPolicyVersion)
	assert.Equal(t, "bea", sel.Exception.Decision.Approver)
	assert.Equal(t, "claude-opus-5-5", sel.Model)
}

// lastEventPayload is the payload of the latest audit event of a unit.
func (e *env) lastEventPayload(storyID, taskID, kind string) map[string]any {
	e.t.Helper()
	var payload map[string]any
	for _, ev := range e.selectionEvents(storyID, 1) {
		if ev.TaskID == taskID && ev.Kind == kind {
			payload = nil
			require.NoError(e.t, json.Unmarshal(ev.Payload, &payload))
		}
	}
	require.NotNil(e.t, payload, "no %s event of unit %s", kind, taskID)
	return payload
}

// A plan approved before a policy version that blocks some of its units is
// unblocked by a person, with no new plan and keeping its approval: an
// approval on behalf of the policy that now requires a person is decided by
// one; units kept as legacy that now must be scored are scored; an exception
// that is no longer allowed is withdrawn. Units that can run stay pinned.
// The audit records the stored version and status the change moves from.
func TestABlockedApprovedPlanIsUnblockedByAPerson(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5")
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5", "implement:claude/claude-sonnet-5-5"}, implementCaps...), nil)
	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Exceptions.RequireApproval = false
		p.Legacy = contracts.LegacyRunAsPlanned
	})
	approve := func(tasks []contracts.PlanTask) contracts.StoryView {
		story := e.planWithTasks(tasks)
		require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
		return story
	}
	auto := approve([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	drop := approve([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	ready := approve(planning.ScoredTasks("a"))
	legacy := e.planWithTasks(planning.ScoredTasks("a"))
	e.legacyPlan(legacy.ID, []contracts.PlanTask{{ID: "a", Title: "A", Model: "claude-haiku-5-5", Effort: "low"}})
	require.NoError(t, e.svc.Approve(e.ctx, legacy.ID, 1))

	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Exceptions.RequireApproval = true
		p.Legacy = contracts.LegacyRequireScoring
	})

	// The approval on behalf of v2 is pending under v3: a person decides it.
	_, err := e.svc.Execute(e.ctx, auto.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "hard (exception_pending)")
	assert.Contains(t, err.Error(), "decide their exception")
	// Its approved scores and risk are not reviewed again: lowering the
	// risk (dropping safeguards) or the scores (band, model and budget)
	// is refused, and so is withdrawing the exception.
	for name, req := range map[string]contracts.EditTaskScoresRequest{
		"risk only":         {Risk: &contracts.TaskRisk{Level: "R0", Reason: "sin riesgo"}},
		"lower scores":      {Scores: []contracts.ScoreChange{{Factor: contracts.FactorUncertainty, Points: 0}}},
		"withdraw":          {WithdrawException: true},
		"withdraw and risk": {WithdrawException: true, Risk: &contracts.TaskRisk{Level: "R0", Reason: "x"}},
	} {
		req.Reason, req.Author = "x", "ana"
		_, err := e.svc.EditTaskScores(e.ctx, auto.ID, 1, "hard", req)
		require.ErrorIs(t, err, planning.ErrConflict, name)
		assert.Contains(t, err.Error(), "waits for the decision on its exception", name)
	}
	unchanged := e.selections(auto.ID, 1)[0].Selection
	assert.Equal(t, "R2", unchanged.Risk.Level)
	assert.Equal(t, []string{"independent_review", "negative_tests"}, unchanged.RequiredChecks)
	assert.Equal(t, 6, unchanged.Total)
	v, err := e.svc.DecideTaskException(e.ctx, auto.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "sigue haciendo falta", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, 3, v.Selection.PolicyVersion)
	payload := e.lastEventPayload(auto.ID, "hard", "exception_decided")
	before := payload["before"].(map[string]any)
	assert.EqualValues(t, 2, before["policy_version"], "the stored version")
	assert.Equal(t, contracts.SelectionReady, before["status"])
	assert.Equal(t, policy.AutoApprover, before["exception_decision"].(map[string]any)["approver"])
	assert.Equal(t, contracts.SelectionExceptionPending, before["active"].(map[string]any)["status"])
	assert.EqualValues(t, 3, payload["policy_version"])
	assert.Equal(t, contracts.StoryApproved, e.get(auto.ID).Status, "the approval stands")
	sel := e.execute(auto.ID).Tasks[0].Selection
	assert.Equal(t, "bea", sel.Exception.Decision.Approver)
	assert.Equal(t, "claude-opus-5-5", sel.Model)

	// A legacy unit must be scored under v3: a person scores it.
	_, err = e.svc.Execute(e.ctx, legacy.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	_, err = e.svc.EditTaskScores(e.ctx, legacy.ID, 1, "a", contracts.EditTaskScoresRequest{
		Scores: []contracts.ScoreChange{{Factor: contracts.FactorUncertainty, Points: 0}, {Factor: contracts.FactorCoupling, Points: 0}, {Factor: contracts.FactorCoordination, Points: 0}, {Factor: contracts.FactorVerification, Points: 1}},
		Risk:   &contracts.TaskRisk{Level: "R0", Reason: "local"}, Reason: "puntuada tras v3", Author: "ana",
	})
	require.NoError(t, err)
	sel = e.execute(legacy.ID).Tasks[0].Selection
	assert.Equal(t, contracts.SelectionReady, sel.Status)
	assert.Equal(t, 3, sel.PolicyVersion)
	assert.False(t, sel.Legacy)

	// A unit that can run stays pinned.
	_, err = e.editScores(ready.ID, "a", "r", contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 2})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "only the units without a runnable selection")

	// An exception v4 no longer allows is withdrawn: the unit runs with its band.
	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Exceptions.Models = []string{"claude-fable-5-1"} })
	_, err = e.svc.Execute(e.ctx, drop.ID, contracts.ExecuteRequest{Model: "claude-haiku-5-5"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "hard (invalid)")
	assert.Contains(t, err.Error(), "withdraw one that is no longer allowed")
	_, err = e.svc.DecideTaskException(e.ctx, drop.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
	require.ErrorIs(t, err, planning.ErrConflict, "nothing to decide")
	for name, req := range map[string]contracts.EditTaskScoresRequest{
		"scores":            {Scores: []contracts.ScoreChange{{Factor: contracts.FactorUncertainty, Points: 0}}},
		"risk":              {Risk: &contracts.TaskRisk{Level: "R0", Reason: "x"}},
		"withdraw + scores": {WithdrawException: true, Scores: []contracts.ScoreChange{{Factor: contracts.FactorUncertainty, Points: 0}}},
		"withdraw + risk":   {WithdrawException: true, Risk: &contracts.TaskRisk{Level: "R0", Reason: "x"}},
	} {
		req.Reason, req.Author = "x", "ana"
		_, err := e.svc.EditTaskScores(e.ctx, drop.ID, 1, "hard", req)
		require.ErrorIs(t, err, planning.ErrConflict, name)
		assert.Contains(t, err.Error(), "only withdrawing it", name)
	}
	v, err = e.svc.EditTaskScores(e.ctx, drop.ID, 1, "hard", contracts.EditTaskScoresRequest{WithdrawException: true, Reason: "opus ya no es una excepción", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Nil(t, v.Selection.Exception)
	payload = e.lastEventPayload(drop.ID, "hard", "score_edited")
	before = payload["before"].(map[string]any)
	assert.EqualValues(t, 2, before["policy_version"])
	assert.Equal(t, contracts.SelectionReady, before["status"])
	assert.Equal(t, contracts.SelectionInvalid, before["active"].(map[string]any)["status"])
	assert.EqualValues(t, 4, payload["after"].(map[string]any)["policy_version"])
	assert.Equal(t, "claude-opus-5-5", payload["exception_withdrawn"].(map[string]any)["model"])
	sel = e.execute(drop.ID).Tasks[0].Selection
	assert.Equal(t, "claude-sonnet-5-5", sel.Model, "the band of 6 points")
	assert.Equal(t, "high", sel.Effort)
	assert.Equal(t, 4, sel.PolicyVersion)
}

// The units of the approved plan of an idea whose implementation failed can
// be unblocked too; an idea that is implementing cannot be changed.
func TestBlockedApprovedPlanOfAFailedImplementation(t *testing.T) {
	e := setupImpl(t)
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, implementCaps...), nil)
	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Exceptions.RequireApproval = false })
	story := e.planWithTasks([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	e.execute(story.ID)
	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Exceptions.RequireApproval = true })
	_, err := e.svc.DecideTaskException(e.ctx, story.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
	require.ErrorIs(t, err, planning.ErrConflict, "a task implements it")

	_, err = e.pool.Exec(e.ctx, `UPDATE stories SET status = $2 WHERE id = $1`, story.ID, contracts.StoryImplementationFailed)
	require.NoError(t, err)
	v, err := e.svc.DecideTaskException(e.ctx, story.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
}

// The edge cases of the review of the units: an approved plan that predates
// the policy and runs as planned is not touched (its units keep their model
// and effort and no selection is stored); withdrawing an exception needs
// one; a request must change something; and the audit of an edit under the
// version the unit was stored with has no replaced active selection.
func TestTaskReviewEdgeCases(t *testing.T) {
	e := setupImpl(t)
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	legacy := e.planWithTasks(planning.ScoredTasks("a"))
	e.legacyPlan(legacy.ID, []contracts.PlanTask{{ID: "a", Title: "A", Model: "claude-haiku-5-5", Effort: "low"}})
	require.NoError(t, e.svc.Approve(e.ctx, legacy.ID, 1))
	_, err := e.editScores(legacy.ID, "a", "r", contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 1})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "unit a is legacy")
	task := e.get(legacy.ID).Plans[0].Tasks[0]
	assert.Equal(t, "claude-haiku-5-5", task.Model, "the approved plan is not rewritten")
	assert.Equal(t, "low", task.Effort)
	assert.Empty(t, e.selections(legacy.ID, 1), "no selection stored")

	open := e.planWithTasks(planning.ScoredTasks("a"))
	_, err = e.svc.EditTaskScores(e.ctx, open.ID, 1, "a", contracts.EditTaskScoresRequest{WithdrawException: true, Reason: "r", Author: "ana"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "has no exception request to withdraw")
	_, err = e.svc.EditTaskScores(e.ctx, open.ID, 1, "a", contracts.EditTaskScoresRequest{Reason: "r", Author: "ana"})
	require.ErrorIs(t, err, planning.ErrInvalid)
	assert.Contains(t, err.Error(), "no scores, risk or exception request to change")

	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Bands[3].Warn = "divide" })
	current := e.planWithTasks(planning.ScoredTasks("a"))
	_, err = e.editScores(current.ID, "a", "r", contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 1})
	require.NoError(t, err)
	before := e.lastEventPayload(current.ID, "a", "score_edited")["before"].(map[string]any)
	assert.EqualValues(t, 3, before["policy_version"])
	assert.NotContains(t, before, "active", "stored with the active version: nothing replaced")
}

// unscoreStored leaves a stored unit unscored, without points for its
// uncertainty: the state of a unit assessed by the planner that the active
// version could leave unscored, which no other path produces today.
func (e *env) unscoreStored(storyID, taskID string) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, `UPDATE task_selections SET status = 'unscored',
		selection = jsonb_set(jsonb_set(selection, '{status}', '"unscored"'), '{scores,uncertainty,points}', 'null')
		WHERE story_id = $1 AND task_id = $2`, storyID, taskID)
	require.NoError(e.t, err)
}

// Every rule of the changes to a blocked unit of an approved plan:
//   - a legacy unit the planner never assessed is scored in several edits,
//     and its risk, which was never approved, is set and changed freely;
//   - a unit the planner assessed keeps its approved risk, which can only be
//     raised, and its exception request cannot be withdrawn while unscored;
//   - a status no change unblocks is refused with its way out;
//   - a rejected exception refuses scores and risk and is withdrawn: the
//     unit runs with its band.
func TestApprovedEditRules(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5")
	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Exceptions.RequireApproval = false
		p.Legacy = contracts.LegacyRunAsPlanned
	})
	legacy := e.planWithTasks(planning.ScoredTasks("a"))
	e.legacyPlan(legacy.ID, []contracts.PlanTask{{ID: "a", Title: "A", Model: "claude-haiku-5-5", Effort: "low"}})
	require.NoError(t, e.svc.Approve(e.ctx, legacy.ID, 1))
	assessed := e.planWithTasks([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	require.NoError(t, e.svc.Approve(e.ctx, assessed.ID, 1))
	legacy2 := e.planWithTasks(planning.ScoredTasks("a"))
	e.legacyPlan(legacy2.ID, []contracts.PlanTask{{ID: "a", Title: "A", Model: "claude-haiku-5-5", Effort: "low"}})
	require.NoError(t, e.svc.Approve(e.ctx, legacy2.ID, 1))
	effort := e.planWithTasks([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	require.NoError(t, e.svc.Approve(e.ctx, effort.ID, 1))
	rejected := e.planWithTasks([]contracts.PlanTask{exceptionTask("claude-opus-5-5", "xhigh")})
	require.NoError(t, e.svc.Approve(e.ctx, rejected.ID, 1))
	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Exceptions.RequireApproval = true
		p.Legacy = contracts.LegacyRequireScoring
	})
	edit := func(storyID, task string, req contracts.EditTaskScoresRequest) (contracts.TaskSelectionView, error) {
		req.Reason, req.Author = "revisión tras v3", "ana"
		return e.svc.EditTaskScores(e.ctx, storyID, 1, task, req)
	}
	pts := func(f string, n int) []contracts.ScoreChange { return []contracts.ScoreChange{{Factor: f, Points: n}} }

	// Scores without a risk would leave the legacy unit invalid, with no way
	// out: refused, and nothing is stored. A level outside R0..R3 is invalid.
	_, err := edit(legacy.ID, "a", contracts.EditTaskScoresRequest{Scores: pts(contracts.FactorUncertainty, 0)})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "would become invalid")
	assert.Contains(t, err.Error(), "set a valid risk level")
	assert.Empty(t, e.selections(legacy.ID, 1), "nothing stored")
	_, err = edit(legacy.ID, "a", contracts.EditTaskScoresRequest{Scores: pts(contracts.FactorUncertainty, 0), Risk: &contracts.TaskRisk{Level: "R9", Reason: "x"}})
	require.ErrorIs(t, err, planning.ErrInvalid)
	assert.Contains(t, err.Error(), `risk level "R9" is not one of R0, R1, R2, R3`)

	// A legacy unit is scored in two steps; its risk is raised and lowered.
	v, err := edit(legacy.ID, "a", contracts.EditTaskScoresRequest{Scores: pts(contracts.FactorUncertainty, 0), Risk: &contracts.TaskRisk{Level: "R0", Reason: "local"}})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionUnscored, v.Selection.Status)
	v, err = edit(legacy.ID, "a", contracts.EditTaskScoresRequest{Risk: &contracts.TaskRisk{Level: "R3", Reason: "toca producción"}})
	require.NoError(t, err, "R0 was never approved: it can be raised")
	assert.Equal(t, []string{"independent_review", "negative_tests", "failure_recovery"}, v.Selection.RequiredChecks)
	_, err = edit(legacy.ID, "a", contracts.EditTaskScoresRequest{Risk: &contracts.TaskRisk{Level: "R2", Reason: "solo staging"}})
	require.NoError(t, err, "nor was R3: a person sets it")
	v, err = edit(legacy.ID, "a", contracts.EditTaskScoresRequest{Scores: []contracts.ScoreChange{
		{Factor: contracts.FactorCoupling, Points: 0}, {Factor: contracts.FactorCoordination, Points: 0}, {Factor: contracts.FactorVerification, Points: 1},
	}})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, "R2", v.Selection.Risk.Level)

	// A legacy unit already stored invalid without a risk (by an edit before
	// that guard) is still scored: a risk and the scores unblock it.
	_, err = edit(legacy2.ID, "a", contracts.EditTaskScoresRequest{Scores: pts(contracts.FactorUncertainty, 0), Risk: &contracts.TaskRisk{Level: "R0", Reason: "local"}})
	require.NoError(t, err)
	_, err = e.pool.Exec(e.ctx, `UPDATE task_selections SET status = 'invalid',
		selection = jsonb_set(jsonb_set(selection, '{status}', '"invalid"'), '{risk,level}', '""')
		WHERE story_id = $1 AND task_id = 'a'`, legacy2.ID)
	require.NoError(t, err)
	require.Equal(t, contracts.SelectionInvalid, e.selections(legacy2.ID, 1)[0].Selection.Status)
	v, err = edit(legacy2.ID, "a", contracts.EditTaskScoresRequest{Risk: &contracts.TaskRisk{Level: "R1", Reason: "local"}, Scores: []contracts.ScoreChange{
		{Factor: contracts.FactorCoupling, Points: 0}, {Factor: contracts.FactorCoordination, Points: 0}, {Factor: contracts.FactorVerification, Points: 0},
	}})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, "R1", v.Selection.Risk.Level)

	// A unit the planner assessed (R2) keeps its approved risk.
	e.unscoreStored(assessed.ID, "hard")
	_, err = edit(assessed.ID, "hard", contracts.EditTaskScoresRequest{Risk: &contracts.TaskRisk{Level: "R0", Reason: "x"}})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "keeps its approved risk R2: it can only be raised")
	_, err = edit(assessed.ID, "hard", contracts.EditTaskScoresRequest{WithdrawException: true})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "is unscored: only scoring it unblocks it")
	v, err = edit(assessed.ID, "hard", contracts.EditTaskScoresRequest{Risk: &contracts.TaskRisk{Level: "R3", Reason: "más salvaguardas"}})
	require.NoError(t, err, "raising it adds safeguards")
	assert.Equal(t, "R3", v.Selection.Risk.Level)

	// A status no change after the approval unblocks.
	// (Stored with the active version, so its stored status is the one used.)
	stuck := e.planWithTasks(planning.ScoredTasks("a"))
	require.NoError(t, e.svc.Approve(e.ctx, stuck.ID, 1))
	e.setStoredStatus(stuck.ID, "a", contracts.SelectionInvalid)
	_, err = edit(stuck.ID, "a", contracts.EditTaskScoresRequest{Scores: pts(contracts.FactorCoupling, 1)})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "which no change after the approval unblocks")

	// A rejected exception is withdrawn; scores and risk are refused meanwhile.
	_, err = e.svc.DecideTaskException(e.ctx, rejected.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: false, Reason: "opus no", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionExceptionRejected, e.selections(rejected.ID, 1)[0].Selection.Status)
	for name, req := range map[string]contracts.EditTaskScoresRequest{
		"scores":          {Scores: pts(contracts.FactorUncertainty, 0)},
		"risk":            {Risk: &contracts.TaskRisk{Level: "R3", Reason: "x"}},
		"withdraw+scores": {WithdrawException: true, Scores: pts(contracts.FactorUncertainty, 0)},
	} {
		_, err := edit(rejected.ID, "hard", req)
		require.ErrorIs(t, err, planning.ErrConflict, name)
		assert.Contains(t, err.Error(), "is exception_rejected because of its exception: only withdrawing it", name)
	}
	v, err = edit(rejected.ID, "hard", contracts.EditTaskScoresRequest{WithdrawException: true})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, "claude-sonnet-5-5", v.Selection.Model, "the band of 6 points")
	assert.Equal(t, "high", v.Selection.Effort)
	assert.Nil(t, v.Selection.Exception)

	// An assessed unit left unscored whose exception the active version no
	// longer allows (xhigh): scoring it leaves it invalid only because of
	// the request, which is stored so; withdrawing the request unblocks it.
	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Exceptions.Efforts = []string{"high", "max"} })
	e.unscoreStored(effort.ID, "hard")
	require.Equal(t, contracts.SelectionUnscored, e.selections(effort.ID, 1)[0].Selection.Status)
	v, err = edit(effort.ID, "hard", contracts.EditTaskScoresRequest{Scores: pts(contracts.FactorUncertainty, 2)})
	require.NoError(t, err, "invalid only because of the exception: stored")
	assert.Equal(t, contracts.SelectionInvalid, v.Selection.Status)
	assert.Contains(t, strings.Join(v.Selection.Problems, "; "), `effort "xhigh" is not an allowed exception`)
	v, err = edit(effort.ID, "hard", contracts.EditTaskScoresRequest{WithdrawException: true})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, "claude-sonnet-5-5", v.Selection.Model)
	assert.Equal(t, "R2", v.Selection.Risk.Level, "the approved risk stays")
}
