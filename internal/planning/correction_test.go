package planning_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/pkg/contracts"
)

// failedIntegration prepares the integration of a ready idea and ends it
// failed.
func (e *implEnv) failedIntegration() (contracts.StoryView, contracts.ExecutionView, contracts.IntegrationOperation) {
	e.t.Helper()
	story, execution := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "key-1")
	require.NoError(e.t, err)
	lease, _ := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeOperationalError, Reason: "git no pudo fusionar"})
	op = e.operation(story.ID, op.ID)
	require.Equal(e.t, contracts.IntegrationOpFailed, op.Status)
	require.Equal(e.t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status)
	return story, execution, op
}

var fix = contracts.CorrectionRequest{Title: "Corregir las pruebas", Spec: "Las pruebas fallan tras mezclar master: arréglalas", Model: "claude-haiku-5-5"}

// A correction merges the target into the branch of the idea first; once the
// merge exists the idea goes back to IMPLEMENTING with its branch active and
// a new implementation run, and the correction unit starts on the merge.
func TestCorrectionReopensTheStoryOnceTheTargetIsMerged(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.failedIntegration()

	sync, err := e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	require.NoError(t, err)
	assert.Equal(t, contracts.SyncRunning, sync.Status)
	assert.Equal(t, "fix-1", sync.Task)
	assert.Equal(t, "master", sync.Target)
	assert.Equal(t, op.ID, sync.Integration)
	assert.Equal(t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status, "nothing changes until the merge exists")
	assert.Equal(t, contracts.StoryBranchReady, e.storyBranches(story.ID)[0].Status)
	assert.Equal(t, sync.OperationID, e.storyBranches(story.ID)[0].LeaseOwner, "the sync holds the branch")
	_, err = e.svc.PrepareIntegration(e.ctx, story.ID, "key-2")
	assert.ErrorIs(t, err, planning.ErrConflict, "not while the sync holds the branch")

	lease, action := e.claimIntegration(contracts.KindSyncTarget)
	require.NotNil(t, action.SyncTarget)
	assert.Equal(t, "abc123def456", action.SyncTarget.ExpectedTip)
	assert.Equal(t, execution.Branch, action.SyncTarget.StoryBranch)
	e.complete(lease, contracts.SyncTargetOutput{Outcome: contracts.OutcomeSynced, Candidate: "5ync00000001", CandidateTree: "7ree2", StoryTip: "5ync00000001",
		StoryTree: "7ree2", TargetTip: "0123456789ab"})

	view := e.get(story.ID)
	assert.Equal(t, contracts.StoryImplementing, view.Status)
	branch := e.storyBranches(story.ID)[0]
	assert.Equal(t, contracts.StoryBranchActive, branch.Status)
	assert.Equal(t, "5ync00000001", branch.TipSha)
	assert.Empty(t, branch.LeaseOwner, "the lease is given back")
	var runs []string
	for _, r := range view.Runs {
		if r.Kind == contracts.KindImplementation {
			runs = append(runs, r.Kind+"/"+r.Status)
		}
	}
	assert.ElementsMatch(t, []string{"implementation/succeeded", "implementation/queued"}, runs, "a new implementation run follows the task")
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionImplementing, got.Status)
	assert.Equal(t, "fix-1", got.Tasks[len(got.Tasks)-1].ID)
	report, err := e.svc.MergeReport(e.ctx, "MR-"+sync.OperationID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOpSyncTarget, report.Operation)
	assert.Equal(t, contracts.MergeOutcomeSynced, report.Outcome)
	assert.Equal(t, contracts.MergeReportFinal, report.Status)

	// The failed operation stays as history.
	assert.Equal(t, contracts.IntegrationOpFailed, e.operation(story.ID, op.ID).Status)
	e.claimAgent()
}

// A merge in conflict leaves the idea ready to integrate, its branch ready,
// and the report with the paths.
func TestCorrectionWhoseMergeConflictsLeavesTheStoryAlone(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.failedIntegration()
	sync, err := e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	require.NoError(t, err)
	lease, _ := e.claimIntegration(contracts.KindSyncTarget)
	e.complete(lease, contracts.SyncTargetOutput{Outcome: contracts.OutcomeConflicts, Reason: "se detiene en a.txt",
		Conflicts: []contracts.IntegrationConflict{{Path: "a.txt", Kind: "content"}}})

	assert.Equal(t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status)
	branch := e.storyBranches(story.ID)[0]
	assert.Equal(t, contracts.StoryBranchReady, branch.Status)
	assert.Equal(t, "abc123def456", branch.TipSha)
	assert.Empty(t, branch.LeaseOwner)
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.SyncConflicts, got.Sync.Status)
	report, err := e.svc.MergeReport(e.ctx, "MR-"+sync.OperationID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOutcomeConflicts, report.Outcome)
	assert.Contains(t, report.ContentMD, "a.txt")
	_, err = e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	require.NoError(t, err, "it can be asked again")
}

func TestCorrectionPreconditions(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.readyCandidate()
	_, err := e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	assert.ErrorIs(t, err, planning.ErrConflict, "a ready operation is cancelled first")
	assert.ErrorContains(t, err, "cancel it")
	_, err = e.svc.CreateCorrection(e.ctx, "I-other", op.ID, fix)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.svc.CreateCorrection(e.ctx, story.ID, "IO-none", fix)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	for _, bad := range []contracts.CorrectionRequest{{Spec: "x"}, {Title: "x"}, {Title: "a\nb", Spec: "x"}} {
		_, err = e.svc.CreateCorrection(e.ctx, story.ID, op.ID, bad)
		assert.ErrorIs(t, err, planning.ErrInvalid, "%+v", bad)
	}
	assert.Equal(t, contracts.IntegrationOpReady, e.operation(story.ID, op.ID).Status)
}

// withSonnet lets the runner of the test run sonnet, the model a correction
// takes when the person chooses none.
func (e *implEnv) withSonnet() {
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-sonnet-5-5"}, publishCaps...), nil)
}

// correctedTask asks for the correction req of the failed operation and
// completes its sync; it returns the unit appended to the task.
func (e *implEnv) correctedTask(storyID, executionID, opID string, req contracts.CorrectionRequest) contracts.ExecutionTaskView {
	e.t.Helper()
	_, err := e.svc.CreateCorrection(e.ctx, storyID, opID, req)
	require.NoError(e.t, err)
	lease, _ := e.claimIntegration(contracts.KindSyncTarget)
	e.complete(lease, contracts.SyncTargetOutput{Outcome: contracts.OutcomeSynced, Candidate: "5ync00000001", CandidateTree: "7ree2", StoryTip: "5ync00000001",
		StoryTree: "7ree2", TargetTip: "0123456789ab"})
	got, err := e.executions.Get(e.ctx, executionID)
	require.NoError(e.t, err)
	return got.Tasks[len(got.Tasks)-1]
}

// Scenario P1.fable, P1.effort: a correction asks for no model that only an
// exception may use and no effort above high, like a task created through
// the API; nothing is created.
func TestCorrectionRefusesFableAndEffortsAboveHigh(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-haiku-5-5", "claude-fable-5-1")
	story, execution, op := e.failedIntegration()
	for _, bad := range []contracts.CorrectionRequest{
		{Model: "claude-fable-5-1"},
		{Model: "claude-haiku-5-5", Effort: "xhigh"},
		{Model: "claude-haiku-5-5", Effort: "max"},
		{Model: "claude-haiku-5-5", Effort: "extreme"},
		{Model: "gpt-x"},
	} {
		bad.Title, bad.Spec = fix.Title, fix.Spec
		_, err := e.svc.CreateCorrection(e.ctx, story.ID, op.ID, bad)
		assert.ErrorIs(t, err, planning.ErrInvalid, "%+v", bad)
	}
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Sync, "no sync was queued")
	assert.Len(t, got.Tasks, len(execution.Tasks))
}

// Scenario P1.default: a correction without model or effort runs on sonnet
// and medium, pinned with a ready selection that carries the budget of that
// band, the delegation of the policy and the checks of risk R1.
func TestCorrectionWithoutModelRunsOnSonnetMediumWithTheBudgetOfItsBand(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5")
	e.withSonnet()
	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		p.Risk["R1"] = contracts.RiskRule{RequiredChecks: []string{"negative_tests"}}
	})
	story, execution, op := e.failedIntegration()
	task := e.correctedTask(story.ID, execution.ID, op.ID, contracts.CorrectionRequest{Title: fix.Title, Spec: fix.Spec})

	assert.Equal(t, "fix-1", task.ID)
	assert.Equal(t, "claude-sonnet-5-5", task.Model)
	assert.Equal(t, "medium", task.Effort)
	require.NotNil(t, task.Selection)
	sel := task.Selection
	assert.False(t, sel.Legacy)
	assert.Equal(t, contracts.SelectionReady, sel.Status)
	assert.Equal(t, "claude-sonnet-5-5", sel.Model)
	assert.Equal(t, "medium", sel.Effort)
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}, sel.Budget, "the budget of the sonnet/medium band")
	assert.True(t, sel.BudgetEnforce)
	assert.Equal(t, "R1", sel.Risk.Level)
	assert.Equal(t, []string{"negative_tests"}, sel.RequiredChecks)
	assert.Equal(t, 3, sel.Total)
	assert.Equal(t, "medium", sel.Complexity)
	assert.Positive(t, sel.PolicyVersion)
}

// Scenario P1.default: the person's model and effort are what the unit runs
// with; the budget is the one of the band for them.
func TestCorrectionTakesTheBudgetOfTheBandOfTheChosenModelAndEffort(t *testing.T) {
	e := setupImpl(t)
	e.svc.RunnerSeen(e.ctx, "runner-1", append([]string{"implement:claude/claude-opus-5-5"}, publishCaps...), nil)
	story, execution, op := e.failedIntegration()
	task := e.correctedTask(story.ID, execution.ID, op.ID, contracts.CorrectionRequest{Title: fix.Title, Spec: fix.Spec, Model: "claude-opus-5-5", Effort: "high"})

	assert.Equal(t, "claude-opus-5-5", task.Model)
	assert.Equal(t, "high", task.Effort)
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 10, MaxMinutes: 90}, task.Selection.Budget)
}

// Scenario P1.default: a model and effort without a band of their own are
// bound by the sonnet/medium budget.
func TestCorrectionWithoutABandOfItsOwnTakesTheBudgetOfSonnetMedium(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.failedIntegration()
	task := e.correctedTask(story.ID, execution.ID, op.ID, fix) // haiku with the default effort: medium
	assert.Equal(t, "claude-haiku-5-5", task.Model)
	assert.Equal(t, "medium", task.Effort)
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}, task.Selection.Budget)
}

// Scenario P1.nopolicy: without a published policy the correction is legacy
// with a fixed budget the circuit enforces.
func TestCorrectionWithoutAPolicyIsLegacyWithAnEnforcedBudget(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.failedIntegration()
	for _, stmt := range []string{`ALTER TABLE selection_policy_versions DISABLE TRIGGER selection_policy_versions_immutable`, `DELETE FROM selection_policy_versions`} {
		_, err := e.pool.Exec(e.ctx, stmt)
		require.NoError(t, err)
	}
	task := e.correctedTask(story.ID, execution.ID, op.ID, fix)

	require.NotNil(t, task.Selection)
	assert.True(t, task.Selection.Legacy)
	assert.True(t, task.Selection.BoundLegacy())
	assert.Equal(t, contracts.TaskBudget{MaxCostUSD: 5, MaxMinutes: 60}, task.Selection.Budget)
	assert.Equal(t, "claude-haiku-5-5", task.Model)
	assert.Equal(t, "medium", task.Effort)
	require.NotNil(t, task.Budget)
	assert.True(t, task.Budget.Enforced)
	assert.Equal(t, 5.0, task.Budget.LimitUSD)
	assert.Equal(t, 60, task.Budget.LimitMinutes)
}

// A model for which the policy has no band is refused: the correction would
// have no budget.
func TestCorrectionOfAModelWithoutABandIsRefused(t *testing.T) {
	e := setupImpl(t)
	story, _, op := e.failedIntegration()
	e.publishPolicy(func(p *contracts.SelectionPolicy) {
		for i := range p.Bands {
			p.Bands[i].Model = "claude-opus-5-5"
		}
	})
	_, err := e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.ErrorContains(t, err, "no band")
}

// Scenario P1.default: which band bounds a correction.
func TestCorrectionBandChoice(t *testing.T) {
	bands := []contracts.PolicyBand{
		{Min: 0, Max: 2, Model: "claude-haiku-5-5", Effort: "low", Budget: contracts.TaskBudget{MaxCostUSD: 1, MaxMinutes: 20}},
		{Min: 3, Max: 4, Model: "claude-sonnet-5-5", Effort: "medium", Budget: contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}},
		{Min: 5, Max: 6, Model: "claude-opus-5-5", Effort: "high", Budget: contracts.TaskBudget{MaxCostUSD: 10, MaxMinutes: 90}},
		{Min: 7, Max: 8, Model: "claude-opus-5-5", Effort: "medium", Budget: contracts.TaskBudget{MaxCostUSD: 12, MaxMinutes: 30}},
		{Min: 9, Max: 9, Model: "claude-opus-5-5", Effort: "low", Budget: contracts.TaskBudget{MaxCostUSD: 12, MaxMinutes: 60}},
	}
	band := func(model, effort string) (int, bool) {
		b, ok := planning.CorrectionBand(bands, model, effort)
		return b.Min, ok
	}
	min, ok := band("claude-opus-5-5", "high")
	assert.True(t, ok)
	assert.Equal(t, 5, min, "the same model and effort")
	min, ok = band("claude-haiku-5-5", "high")
	assert.True(t, ok)
	assert.Equal(t, 3, min, "else the sonnet/medium band")

	bands = slices.DeleteFunc(bands, func(b contracts.PolicyBand) bool { return b.Model == "claude-sonnet-5-5" })
	min, ok = band("claude-opus-5-5", "xhigh")
	assert.True(t, ok)
	assert.Equal(t, 9, min, "else the largest budget of the model: the cost first, then the time")
	_, ok = band("claude-sonnet-5-5", "high")
	assert.False(t, ok, "a model without a band")
}

// runnerWith registers the runner of the test with the capabilities to
// implement with haiku, the idea branches and the given enforcement ones.
func (e *implEnv) runnerWith(enforcement ...string) {
	caps := append([]string{contracts.CapabilityImplement, "implement:claude/claude-haiku-5-5", contracts.CapabilityStoryBranches}, enforcement...)
	e.svc.RunnerSeen(e.ctx, "runner-1", append(caps, testCaps...), nil)
}

// Scenario P1.default: the correction needs a runner that can impose what its
// selection requires: with the policy the cost cap, the ban on delegating and
// the effort; no runner without them takes it, and nothing is queued.
func TestCorrectionRequiresTheEnforcementOfItsPolicySelection(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.failedIntegration()

	for name, caps := range map[string][]string{
		"no enforcement":       nil,
		"no cost cap":          {contracts.CapabilityDisallowTools, contracts.CapabilityEffort},
		"no ban on delegating": {contracts.CapabilityBudgetCap, contracts.CapabilityEffort},
		"no effort":            {contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools},
	} {
		e.runnerWith(caps...)
		_, err := e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
		assert.ErrorIs(t, err, planning.ErrConflict, name)
		assert.ErrorContains(t, err, "capabilities", name)
	}
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Sync, "nothing was queued")

	e.runnerWith(enforceCaps...)
	_, err = e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	require.NoError(t, err, "a runner that enforces it takes the correction")
}

// Scenario P1.nopolicy: the legacy correction only requires the cost cap.
func TestCorrectionWithoutAPolicyRequiresTheCostCap(t *testing.T) {
	e := setupImpl(t)
	story, execution, op := e.failedIntegration()
	for _, stmt := range []string{`ALTER TABLE selection_policy_versions DISABLE TRIGGER selection_policy_versions_immutable`, `DELETE FROM selection_policy_versions`} {
		_, err := e.pool.Exec(e.ctx, stmt)
		require.NoError(t, err)
	}

	e.runnerWith(contracts.CapabilityDisallowTools, contracts.CapabilityEffort)
	_, err := e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	assert.ErrorIs(t, err, planning.ErrConflict)
	assert.ErrorContains(t, err, contracts.CapabilityBudgetCap)
	got, err := e.executions.Get(e.ctx, execution.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Sync, "nothing was queued")

	e.runnerWith(contracts.CapabilityBudgetCap)
	_, err = e.svc.CreateCorrection(e.ctx, story.ID, op.ID, fix)
	require.NoError(t, err, "the cost cap is all it needs")
}

// Scenario P1.default: the delegation of the policy is the one of the
// snapshot, which decides what the runner bans and what is reported as a
// violation.
func TestCorrectionTakesTheDelegationOfThePolicy(t *testing.T) {
	e := setupImpl(t)
	want := contracts.PolicyDelegation{AllowSubagents: true, AllowedSubagentModels: []string{"claude-haiku-5-5"}, SharedBudget: false}
	e.publishPolicy(func(p *contracts.SelectionPolicy) { p.Delegation = want })
	story, execution, op := e.failedIntegration()
	e.runnerWith(contracts.CapabilityBudgetCap, contracts.CapabilityEffort) // subagents are allowed: no ban to impose
	task := e.correctedTask(story.ID, execution.ID, op.ID, fix)

	require.NotNil(t, task.Selection)
	assert.Equal(t, want, task.Selection.Delegation)
}
