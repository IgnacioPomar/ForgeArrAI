package circuit_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// finalizeFlow is a schema v4 flow: each unit is tested and published, and
// the final stage tests the whole idea (the system check) before it
// finalizes it. repair adds a final step that may change the code; gates is
// the "gates" section ("" for the defaults).
func finalizeFlow(repair bool, gates string) string {
	final := `{"id": "system_tests", "kind": "tool", "tool": "system-tests", "check": "system"},
	    {"id": "finalize", "kind": "finalize_idea", "after": ["system_tests"]}`
	if repair {
		final = `{"id": "repair", "kind": "agent", "prompt": "implementer@1", "session": "new"},
	    {"id": "system_tests", "kind": "tool", "tool": "system-tests", "check": "system", "after": ["repair"]},
	    {"id": "finalize", "kind": "finalize_idea", "after": ["system_tests"]}`
	}
	if gates != "" {
		gates = `"gates": {` + gates + `},`
	}
	return `{
  "schema_version": 4,
  "policy": "untested",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "system": {"type": "system", "scope": "final", "required": true}
  },
  ` + gates + `
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests"},
    {"id": "publish", "kind": "publish_unit", "after": ["tests"]}
  ],
  "final": [` + final + `],
  "tools": {
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"},
    "system-tests": {"command": "go test -tags=system ./...", "evaluator": "go-test-json"}
  }
}`
}

// finalizeTask is a task of the idea I-1 with a branch per idea and one
// unit, on the schema v4 flow def.
func finalizeTask(def string) contracts.CreateTaskRequest {
	req := flowTask(def)
	req.IdeaID, req.Integrate = "I-1", false
	req.Lifecycle, req.IdeaBranchID, req.Branch = contracts.LifecycleIdeaBranchV1, "IB-1", "forge/the_idea"
	req.Units = req.Units[:1]
	return req
}

// publishedUnit takes the first unit through its tests and its publication:
// the idea ends at s1, whose tree is t1.
func publishedUnit(t *testing.T, c *circuit.Circuit, q *work.Queue) {
	t.Helper()
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t1")
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))
}

// systemTests passes the system check of the final stage on commit.
func systemTests(t *testing.T, c *circuit.Circuit, q *work.Queue, commit string, branch *contracts.UnitBranchCreated) contracts.RunnerAction {
	t.Helper()
	return step(t, c, q, "system_tests", func(contracts.RunnerAction) any {
		out := passed(commit)
		out.TargetTree = "t1"
		out.UnitBranch = branch
		return out
	})
}

// The final stage works away from the branch of the idea, in a unit of its
// own that starts at the published tip. With nothing to repair the idea is
// finalized at once: its system check holds on the tip, the platform records
// the idea as ready, and nothing else runs. The task ends green and the idea
// does not move.
func TestFinalizeLeavesTheIdeaReadyWithoutRepair(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	task, err := c.Create(ctx, finalizeTask(finalizeFlow(false, "")))
	require.NoError(t, err)
	publishedUnit(t, c, q)
	mid := get(t, c, task.ID)
	require.NotNil(t, mid.FinalUnit, "the final stage has a unit of its own")
	assert.Equal(t, contracts.FinalUnitID, mid.FinalUnit.ID)
	assert.Equal(t, "s1", mid.FinalUnit.BaseCommit)

	action := systemTests(t, c, q, "s1", nil)
	assert.Equal(t, &contracts.WorkspaceUnit{Index: 2, ID: contracts.FinalUnitID, Base: "s1"}, action.Workspace.Unit,
		"away from the branch of the idea, on the tip it published")
	assert.Equal(t, "s1", action.Tool.TargetCommit)

	view := get(t, c, task.ID)
	assert.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	assert.Equal(t, "s1", view.IdeaTipSHA)
	assert.Equal(t, "DONE", flowStatus(t, view)["finalize"])
	require.NotNil(t, view.Finalization)
	assert.Equal(t, contracts.FinalizationDone, view.Finalization.Phase)
	assert.Equal(t, "s1", view.Finalization.Tip)
	assert.Equal(t, []circuit.FinalizedIdea{{IdeaBranchID: "IB-1", TaskID: task.ID, ExpectedTip: "s1", Tip: "s1"}}, pubs.finalized)
	finalized := eventsOf(view, contracts.EventFinalization)
	require.Len(t, finalized, 1)
	assert.Equal(t, "s1", finalized[0].NewCommit)
	assert.Equal(t, "finalize", finalized[0].StepID)
	assert.Equal(t, contracts.CheckPassed, evidenceOf(t, view, "system", workflowdef.ScopeFinal, "").Status)
	noWork(t, q)
}

// The steps of the final stage that change the code work on a branch of
// their own. Before the idea is finalized, the repair is published into it
// as one squash commit, checked by the publish_unit gate like any unit; the
// evidence of the final stage holds on the squash, which has the tree it was
// produced on, so the gate of finalize_idea runs nothing.
func TestFinalizePublishesTheRepairAsASquash(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	task, err := c.Create(ctx, finalizeTask(finalizeFlow(true, "")))
	require.NoError(t, err)
	publishedUnit(t, c, q)

	repair := step(t, c, q, "repair", func(a contracts.RunnerAction) any {
		out := delivered("c9", a.Agent.SessionID)
		out.UnitBase = "s1"
		out.UnitBranch = &contracts.UnitBranchCreated{Name: "agent_9", BaseSHA: "s1"}
		return out
	})
	assert.Equal(t, &contracts.WorkspaceUnit{Index: 2, ID: contracts.FinalUnitID, Base: "s1"}, repair.Workspace.Unit)
	assert.Nil(t, repair.Agent.Unit, "the final stage is not a unit of the plan")
	systemTests(t, c, q, "c9", nil)
	assert.Equal(t, "agent_9", get(t, c, task.ID).FinalUnit.UnitBranch)
	systemAction := get(t, c, task.ID)
	require.Equal(t, contracts.TaskPublishing, systemAction.Status, "the repair is published before the idea is finalized")

	prepare := finalPublishPhase(t, c, q, contracts.PublishPrepare, prepared1("s2", "t2", "s1")).PublishUnit
	assert.Equal(t, contracts.FinalUnitID, prepare.UnitID)
	assert.Equal(t, "Reparación final de la idea", prepare.Title)
	assert.Equal(t, "agent_9", prepare.UnitBranch)
	assert.Equal(t, "c9", prepare.SourceTip)
	assert.Equal(t, "s1", prepare.ExpectedTip)

	// The unit tests have no evidence of the tree of the repair: they run
	// on the candidate, in a worktree apart.
	action := step(t, c, q, "tests", func(contracts.RunnerAction) any { return passedTree("s2", "t2") })
	assert.Equal(t, "s2", action.Tool.TargetCommit)
	assert.Equal(t, &contracts.WorkspaceUnit{Index: 2, ID: contracts.FinalUnitID, Base: "s1", Branch: "agent_9", Candidate: "s2"}, action.Workspace.Unit)
	finalPublishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s2", "t2"))

	view := get(t, c, task.ID)
	assert.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	assert.Equal(t, "s2", view.IdeaTipSHA, "the idea moved to the squash of the repair")
	assert.Equal(t, "s2", view.LastCommit)
	assert.Equal(t, "t2", view.IdeaTipTree)
	assert.Equal(t, "s2", view.FinalUnit.SquashCommit)
	assert.Equal(t, contracts.PublicationDone, view.FinalUnit.Publication.Phase)
	require.Len(t, pubs.records, 2)
	assert.Equal(t, circuit.PublishedUnit{IdeaBranchID: "IB-1", TaskID: task.ID, UnitID: contracts.FinalUnitID, UnitBranch: "agent_9",
		OperationID: view.FinalUnit.Publication.OperationID, Outcome: contracts.OutcomePublished, ExpectedTip: "s1", Commit: "s2", SourceTip: "c9",
		PrivateRef: view.FinalUnit.Publication.PrivateRef}, pubs.records[1])
	assert.Equal(t, []circuit.FinalizedIdea{{IdeaBranchID: "IB-1", TaskID: task.ID, ExpectedTip: "s2", Tip: "s2"}}, pubs.finalized)
	e := evidenceOf(t, view, "system", workflowdef.ScopeFinal, "")
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "s2", e.Commit, "the evidence of the repair holds on its squash")
	assert.Equal(t, "t2", e.TreeSHA)
	assert.Equal(t, contracts.CheckPassed, evidenceOf(t, view, "unit-tests", workflowdef.ScopePublish, contracts.FinalUnitID).Status)
	var carried []contracts.TaskEvent
	for _, ev := range eventsOf(view, contracts.EventGate) {
		if ev.CheckID == "system" {
			carried = append(carried, ev)
		}
	}
	require.Len(t, carried, 1)
	assert.Equal(t, contracts.ReasonTreeIdentical, carried[0].Reason)
	assert.Equal(t, "c9", carried[0].OldCommit)
	assert.Equal(t, "s2", carried[0].NewCommit)
	assert.Less(t, indexOfEvent(view, contracts.EventPublication, "s2"), indexOfEvent(view, contracts.EventFinalization, "s2"))
	noWork(t, q)
}

// finalPublishPhase runs the next publication item, which must be of phase and
// belong to the finalize_idea step, with output.
func finalPublishPhase(t *testing.T, c *circuit.Circuit, q *work.Queue, phase string, output contracts.PublishUnitOutput) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, "finalize", action.StepID, lease.WorkItemID)
	require.NotNil(t, action.PublishUnit)
	require.Equal(t, phase, action.PublishUnit.Phase)
	complete(t, c, q, lease, output)
	return action
}

func indexOfEvent(v contracts.TaskView, kind, commit string) int {
	for i, ev := range v.Events {
		if ev.Kind == kind && ev.NewCommit == commit {
			return i
		}
	}
	return -1
}

// A final stage that left its branch as it found it publishes nothing: the
// unit of the final stage ends as no_changes, its branch goes, and the idea
// is finalized where it was.
func TestFinalizeDiscardsTheBranchOfAnUnchangedFinalStage(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	task, err := c.Create(ctx, finalizeTask(finalizeFlow(false, "")))
	require.NoError(t, err)
	publishedUnit(t, c, q)
	systemTests(t, c, q, "s1", &contracts.UnitBranchCreated{Name: "agent_9", BaseSHA: "s1"})
	finalPublishPhase(t, c, q, contracts.PublishPrepare, contracts.PublishUnitOutput{Outcome: contracts.OutcomeNoChanges, SourceTree: "t1", IdeaTip: "s1",
		Reason: "la unidad deja el árbol de la idea como estaba"})

	view := get(t, c, task.ID)
	assert.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	assert.Equal(t, "s1", view.IdeaTipSHA)
	assert.Equal(t, contracts.OutcomeNoChanges, view.FinalUnit.Publication.Outcome)
	assert.Empty(t, view.FinalUnit.SquashCommit)
	require.Len(t, pubs.finalized, 1)
	assert.Equal(t, "s1", pubs.finalized[0].Tip)
	noWork(t, q)
}

// The checks the finalize_idea gate declares run on the tip of the idea in
// a worktree apart, whatever their scope, when their evidence cannot be
// reused. A check that fails stops the finalization without moving
// anything; a retry runs the gate again. Urgency does not skip them.
func TestFinalizeGateRunsItsChecksOnTheTipAndStopsWhenOneFails(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	req := finalizeTask(finalizeFlow(false, `"finalize_idea": {"check_types": ["unit", "system"], "skip_if_tree_tested": false}`))
	req.UrgentSkipPublishChecks, req.UrgentSkipBy = true, "api"
	task, err := c.Create(ctx, req)
	require.NoError(t, err)
	publishedUnit(t, c, q)
	systemTests(t, c, q, "s1", nil)

	action := step(t, c, q, "tests", func(contracts.RunnerAction) any { return tested(contracts.OutcomeTestsFailed, "s1") })
	assert.Equal(t, "s1", action.Tool.TargetCommit)
	assert.Equal(t, &contracts.WorkspaceUnit{Index: 2, ID: contracts.FinalUnitID, Base: "s1", Candidate: "s1"}, action.Workspace.Unit,
		"in a worktree apart, at the tip of the idea")
	view := get(t, c, task.ID)
	require.Equal(t, contracts.TaskWaitingHuman, view.Status)
	assert.Equal(t, "finalize", view.Pause.StepID)
	assert.Contains(t, view.Pause.Message, "check unit-tests failed on the tip s1 of the idea")
	assert.Contains(t, view.Pause.Diagnostics, "--- FAIL: TestSum")
	assert.Equal(t, "FAILED", flowStatus(t, view)["finalize"])
	assert.Equal(t, contracts.FinalizationStopped, view.Finalization.Phase)
	assert.Equal(t, contracts.CheckFailed, evidenceOf(t, view, "unit-tests", workflowdef.ScopeFinal, "").Status)
	assert.Empty(t, pubs.finalized)
	noWork(t, q)

	_, err = c.Respond(ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	step(t, c, q, "tests", func(contracts.RunnerAction) any { return passedTree("s1", "t1") })
	view = get(t, c, task.ID)
	assert.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	assert.Equal(t, 2, view.Finalization.Runs)
	assert.Equal(t, contracts.CheckPassed, evidenceOf(t, view, "unit-tests", workflowdef.ScopeFinal, "").Status)
	require.Len(t, pubs.finalized, 1)
	noWork(t, q)
}

// With skip_if_tree_tested the gate reuses the evidence of the tree of the
// tip, which the tests of the unit passed on: nothing runs again.
func TestFinalizeGateReusesTheEvidenceOfTheSameTree(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	task, err := c.Create(ctx, finalizeTask(finalizeFlow(false, `"finalize_idea": {"check_types": ["unit", "system"], "skip_if_tree_tested": true}`)))
	require.NoError(t, err)
	publishedUnit(t, c, q)
	systemTests(t, c, q, "s1", nil)

	view := get(t, c, task.ID)
	assert.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	var reused []contracts.TaskEvent
	for _, ev := range eventsOf(view, contracts.EventGate) {
		if ev.CheckID == "unit-tests" && ev.Unit == "" {
			reused = append(reused, ev)
		}
	}
	require.Len(t, reused, 1)
	assert.Equal(t, contracts.ReasonTreeIdentical, reused[0].Reason)
	assert.Equal(t, "s1", reused[0].NewCommit)
	e := evidenceOf(t, view, "unit-tests", workflowdef.ScopeFinal, "")
	assert.Equal(t, contracts.CheckPassed, e.Status)
	assert.Equal(t, "t1", e.TreeSHA)
	noWork(t, q)
}

// A task without units works on the branch of the idea itself: the idea is
// finalized at the last commit, which the platform is told to record as the
// tip.
func TestFinalizeATaskWithoutUnits(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{}
	c.SetPublications(pubs)
	ctx := context.Background()
	task, err := c.Create(ctx, ideaTask())
	require.NoError(t, err)
	assert.Equal(t, "PENDING", flowStatus(t, task)["finalize"])
	step(t, c, q, "implement", func(a contracts.RunnerAction) any {
		out := delivered("c1", a.Agent.SessionID)
		out.IdeaBranch = &contracts.IdeaBranchCreated{Name: "forge/the_idea", Target: "main", BaseSHA: "b4se"}
		return out
	})
	step(t, c, q, circuit.StepTests, func(contracts.RunnerAction) any { return passed("c1") })

	view := get(t, c, task.ID)
	assert.Equal(t, contracts.TaskTestsGreen, view.Status, view.BlockedReason)
	assert.Nil(t, view.FinalUnit)
	assert.Equal(t, "c1", view.IdeaTipSHA)
	assert.Equal(t, []circuit.FinalizedIdea{{IdeaBranchID: "IB-1", TaskID: task.ID, ExpectedTip: "b4se", Tip: "c1"}}, pubs.finalized)
	noWork(t, q)
}

// A platform that cannot record the idea as ready leaves the task waiting
// for a person; the retry records it, as the gate still holds.
func TestFinalizeWaitsUntilThePlatformRecordsTheIdea(t *testing.T) {
	c, q := setup(t)
	pubs := &fakePublications{failFinalize: assert.AnError}
	c.SetPublications(pubs)
	ctx := context.Background()
	task, err := c.Create(ctx, finalizeTask(finalizeFlow(false, "")))
	require.NoError(t, err)
	publishedUnit(t, c, q)
	systemTests(t, c, q, "s1", nil)

	view := get(t, c, task.ID)
	require.Equal(t, contracts.TaskWaitingHuman, view.Status)
	assert.Contains(t, view.Pause.Message, "the platform could not record it as ready")
	assert.Equal(t, contracts.FinalizationStopped, view.Finalization.Phase)

	_, err = c.Respond(ctx, task.ID, contracts.TaskHumanResponse{Decision: contracts.DecisionRetry})
	require.NoError(t, err)
	view = get(t, c, task.ID)
	assert.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	require.Len(t, pubs.finalized, 1)
}

// The gate in flight survives a restart of the server: the result of its
// check is applied as a check of the gate, not as a step of the flow.
func TestFinalizeGateSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	c, q := setup(t)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(ctx, store))
	task, err := c.Create(ctx, finalizeTask(finalizeFlow(false, `"finalize_idea": {"check_types": ["unit", "system"], "skip_if_tree_tested": false}`)))
	require.NoError(t, err)
	publishedUnit(t, c, q)
	systemTests(t, c, q, "s1", nil)
	lease, _ := claimFor(t, q, "r1", caps("opus"))
	before := get(t, c, task.ID)
	assert.Equal(t, contracts.CheckRunning, evidenceOf(t, before, "unit-tests", workflowdef.ScopeFinal, "").Status)

	c = circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, c.Restore(ctx, store))
	assert.Equal(t, before.Finalization, get(t, c, task.ID).Finalization)
	complete(t, c, q, lease, passedTree("s1", "t1"))

	view := get(t, c, task.ID)
	assert.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	assert.Equal(t, contracts.FinalizationDone, view.Finalization.Phase)
}

// A schema v4 flow only runs in a task that does not integrate by itself.
func TestSchemaV4FlowNeedsTheIdeaBranchLifecycle(t *testing.T) {
	c, _ := setup(t)
	req := finalizeTask(finalizeFlow(false, ""))
	req.Lifecycle, req.IdeaBranchID = contracts.LifecycleLegacyIntegrate, ""
	_, err := c.Create(context.Background(), req)
	assert.ErrorIs(t, err, circuit.ErrInvalid)
}
