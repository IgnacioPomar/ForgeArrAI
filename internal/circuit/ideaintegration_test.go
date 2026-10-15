package circuit_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// fakeIntegrations keeps every state of the integrations it records, in
// order; fail fails the next record, and failOn the next record of that
// status.
type fakeIntegrations struct {
	records []circuit.IntegrationRecord
	fail    error
	failOn  string
}

func (f *fakeIntegrations) RecordIntegration(_ context.Context, r circuit.IntegrationRecord) error {
	if err := f.fail; err != nil {
		f.fail = nil
		return err
	}
	if f.failOn != "" && f.failOn == r.Integration.Status {
		f.failOn = ""
		return errors.New("database down")
	}
	f.records = append(f.records, r)
	return nil
}

// statuses are the statuses and checkpoints recorded, in order.
func (f *fakeIntegrations) statuses() []string {
	var out []string
	for _, r := range f.records {
		out = append(out, r.Integration.Status+"/"+r.Integration.Checkpoint)
	}
	return out
}

// integrationFlow is finalizeFlow with an adversary that reviews each unit
// after its tests, when review is set.
func integrationFlow(review bool) string {
	if !review {
		return finalizeFlow(false, "")
	}
	return `{
  "schema_version": 4,
  "policy": "untested",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true},
    "system": {"type": "system", "scope": "final", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests"},
    {"id": "review", "kind": "agent", "prompt": "adversary@1", "session": "new", "output": "findings", "after": ["tests"], "check": "review"},
    {"id": "publish", "kind": "publish_unit", "after": ["review"]}
  ],
  "final": [
    {"id": "system_tests", "kind": "tool", "tool": "system-tests", "check": "system"},
    {"id": "finalize", "kind": "finalize_idea", "after": ["system_tests"]}
  ],
  "tools": {
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json"},
    "system-tests": {"command": "go test -tags=system ./...", "evaluator": "go-test-json"}
  }
}`
}

// readyTask takes a task of the idea I-1 with one unit through its
// development: the unit is published as s1 (tree t1) and the idea is
// finalized there, ready to integrate into main.
func readyTask(t *testing.T, review bool) (*circuit.Circuit, *work.Queue, *fakePublications, *fakeIntegrations, string) {
	t.Helper()
	c, q := setup(t)
	pubs, ins := &fakePublications{}, &fakeIntegrations{}
	c.SetPublications(pubs)
	c.SetIntegrations(ins)
	task, err := c.Create(context.Background(), finalizeTask(integrationFlow(review)))
	require.NoError(t, err)
	implementUnit(t, c, q, "c1", "agent_1", "b4se", "t1")
	if review {
		step(t, c, q, "review", func(a contracts.RunnerAction) any { return delivered("c1", a.Agent.SessionID) })
	}
	publishPhase(t, c, q, contracts.PublishPrepare, prepared1("s1", "t1", "b4se"))
	publishPhase(t, c, q, contracts.PublishAdvance, publishedAt("s1", "t1"))
	systemTests(t, c, q, "s1", nil)
	view := get(t, c, task.ID)
	require.Equal(t, contracts.TaskDelivered, view.Status, view.BlockedReason)
	require.Equal(t, contracts.FinalizationDone, view.Finalization.Phase)
	noWork(t, q)
	pubs.acquired, pubs.released = nil, nil
	return c, q, pubs, ins, task.ID
}

func prepareIO1(t *testing.T, c *circuit.Circuit, id string) contracts.TaskView {
	t.Helper()
	view, err := c.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: "IO-1", Target: "main", IdeaTip: "s1"})
	require.NoError(t, err)
	return view
}

// preparation runs the next item, which must be the preparation of IO-1,
// with output, and returns its action.
func preparation(t *testing.T, c *circuit.Circuit, q *work.Queue, output contracts.IntegrationPrepareOutput) contracts.RunnerAction {
	t.Helper()
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.Equal(t, contracts.KindIntegrationPrepare, lease.Kind, lease.WorkItemID)
	require.NotNil(t, action.IntegrationPrepare)
	complete(t, c, q, lease, output)
	return action
}

// mergedAt is a prepared candidate m1 on the target tip tip, with tree.
func mergedAt(tip, tree string) contracts.IntegrationPrepareOutput {
	return contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomePrepared, CandidateRef: "refs/heads/forge/integrations/IO-1",
		Candidate: "m1", CandidateTree: tree, IdeaTip: "s1", IdeaTree: "t1", TargetTip: tip, TargetTree: "tb", MergeBase: "b4se", FastForward: tip == "b4se"}
}

// The idea is merged into a candidate the runner prepares, on its own: the
// task, which ended, is not touched. When the target did not move the merge
// has the tree of the idea, so the integration gate (every required check by
// default) reuses the evidence of that tree and nothing runs again: the
// candidate is ready at once. The branch of the idea is held while it
// prepares, and every step is recorded.
func TestIntegrationOfAnIdeaWhoseTargetDidNotMove(t *testing.T) {
	c, q, pubs, ins, id := readyTask(t, false)
	view := prepareIO1(t, c, id)
	require.NotNil(t, view.IdeaIntegration)
	assert.Equal(t, contracts.TaskDelivered, view.Status, "the task is not touched")
	assert.Equal(t, contracts.IntegrationOpPreparing, view.IdeaIntegration.Status)
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs.acquired, "the branch of the idea is held by the operation")

	action := preparation(t, c, q, mergedAt("b4se", "t1"))
	assert.Equal(t, &contracts.IntegrationPrepareSpec{OperationID: "IO-1", IdeaID: "I-1", IdeaBranch: "forge/the_idea", IdeaTip: "s1", Target: "main",
		CandidateRef: "refs/heads/forge/integrations/IO-1", Title: "Merge branch 'forge/the_idea' into main"}, action.IntegrationPrepare)
	assert.Equal(t, "main", action.Workspace.BaseRef)
	assert.Equal(t, "forge/the_idea", action.Workspace.Branch)
	assert.Nil(t, action.Workspace.Unit)
	assert.Nil(t, action.Workspace.Integration)

	view = get(t, c, id)
	in := view.IdeaIntegration
	require.NotNil(t, in)
	prep := view.Executions[len(view.Executions)-1]
	assert.Equal(t, contracts.KindIntegrationPrepare, prep.Kind)
	assert.Equal(t, "s1", prep.TargetCommit, "it prepares the tip of the idea")
	assert.Equal(t, contracts.OutcomePrepared, prep.Outcome)
	assert.Equal(t, contracts.IntegrationOpReady, in.Status, in.Reason)
	assert.Equal(t, contracts.CheckpointChecked, in.Checkpoint)
	assert.Equal(t, "m1", in.Candidate)
	assert.Equal(t, "b4se", in.TargetTip)
	assert.True(t, in.FastForward)
	assert.Equal(t, contracts.TaskDelivered, view.Status)
	for _, check := range []string{"unit-tests", "system"} {
		e := evidenceOf(t, view, check, workflow.ScopeIntegration, "")
		assert.Equal(t, contracts.CheckPassed, e.Status, check)
		assert.Equal(t, "m1", e.Commit)
		assert.Equal(t, "t1", e.TreeSHA)
	}
	var reused []string
	for _, e := range eventsOf(view, contracts.EventGate) {
		if e.NewCommit == "m1" && e.Reason == contracts.ReasonTreeIdentical {
			reused = append(reused, e.CheckID)
		}
	}
	assert.Equal(t, []string{"unit-tests", "system"}, reused, "nothing ran again")
	var steps []string
	for _, e := range eventsOf(view, contracts.EventIntegration) {
		steps = append(steps, e.Reason)
	}
	assert.Equal(t, []string{contracts.ReasonCandidateCreated, contracts.ReasonCandidateChecked}, steps)
	assert.Equal(t, []string{"preparing/candidate_created", "ready/checked"}, ins.statuses())
	assert.Equal(t, circuit.IntegrationRecord{IdeaID: "I-1", IdeaBranchID: "IB-1", TaskID: id, Integration: *in}, ins.records[1])
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released, "the lease is given back once it is ready")
	noWork(t, q)

	again, err := c.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: "IO-1", Target: "main"})
	require.NoError(t, err)
	assert.Equal(t, view.IdeaIntegration, again.IdeaIntegration, "asked again, the same operation is returned")
	_, err = c.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: "IO-2", Target: "main"})
	assert.ErrorIs(t, err, circuit.ErrConflict, "another operation while one is in flight")
	noWork(t, q)
}

// When the target moved the merge has a tree of its own: the checks run on
// the candidate, one at a time, in its worktree apart, renewing the lease.
// One that fails fails the operation; the target did not move and the task
// is not touched.
func TestIntegrationRunsTheChecksOnACandidateOfAnotherTree(t *testing.T) {
	c, q, pubs, ins, id := readyTask(t, false)
	prepareIO1(t, c, id)
	preparation(t, c, q, mergedAt("m4in", "t2"))

	view := get(t, c, id)
	assert.Equal(t, contracts.IntegrationOpPreparing, view.IdeaIntegration.Status)
	assert.Equal(t, contracts.CheckpointCandidateCreated, view.IdeaIntegration.Checkpoint)
	assert.False(t, view.IdeaIntegration.FastForward)
	tests := step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })
	assert.Equal(t, &contracts.WorkspaceIntegration{OperationID: "IO-1", CandidateBranch: "forge/integrations/IO-1", Candidate: "m1"}, tests.Workspace.Integration)
	assert.Nil(t, tests.Workspace.Unit)
	assert.Equal(t, "m1", tests.Tool.TargetCommit)
	assert.Equal(t, "main", tests.Workspace.BaseRef)
	assert.Equal(t, contracts.CheckPassed, evidenceOf(t, get(t, c, id), "unit-tests", workflow.ScopeIntegration, "").Status)

	step(t, c, q, "system_tests", func(a contracts.RunnerAction) any {
		require.NotNil(t, a.Workspace.Integration)
		out := tested(contracts.OutcomeTestsFailed, "m1")
		out.TargetTree = "t2"
		return out
	})
	view = get(t, c, id)
	in := view.IdeaIntegration
	assert.Equal(t, contracts.IntegrationOpFailed, in.Status)
	assert.Equal(t, contracts.CheckpointCandidateCreated, in.Checkpoint, "it got as far as the candidate")
	assert.Contains(t, in.Reason, "check system failed on the candidate m1")
	assert.Contains(t, in.Diagnostics, "--- FAIL: TestSum")
	assert.Equal(t, contracts.CheckFailed, evidenceOf(t, view, "system", workflow.ScopeIntegration, "").Status)
	assert.Equal(t, contracts.TaskDelivered, view.Status)
	assert.Equal(t, []string{"preparing/candidate_created", "failed/candidate_created"}, ins.statuses())
	assert.Equal(t, []string{"IB-1/IO-1", "IB-1/IO-1", "IB-1/IO-1"}, pubs.acquired, "taken, then renewed before each check")
	assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
	noWork(t, q)

	// A failed operation is over: another one can start.
	view, err := c.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: "IO-2", Target: "main"})
	require.NoError(t, err)
	assert.Equal(t, "IO-2", view.IdeaIntegration.OperationID)
	assert.Equal(t, "refs/heads/forge/integrations/IO-2", view.IdeaIntegration.CandidateRef)
}

// A review is kept on a candidate with the tree of the idea it reviewed; on
// a candidate of another tree the reviewer reviews it in a session of its
// own, and blocking findings fail the operation.
func TestIntegrationReviews(t *testing.T) {
	t.Run("same tree", func(t *testing.T) {
		c, q, _, _, id := readyTask(t, true)
		prepareIO1(t, c, id)
		preparation(t, c, q, mergedAt("b4se", "t1"))
		view := get(t, c, id)
		assert.Equal(t, contracts.IntegrationOpReady, view.IdeaIntegration.Status, view.IdeaIntegration.Reason)
		review := evidenceOf(t, view, "review", workflow.ScopeIntegration, "")
		assert.Equal(t, contracts.CheckPassed, review.Status)
		assert.Equal(t, "m1", review.Commit)
		assert.Contains(t, review.Diagnostics, "kept")
		noWork(t, q)
	})
	t.Run("another tree", func(t *testing.T) {
		c, q, _, _, id := readyTask(t, true)
		prepareIO1(t, c, id)
		preparation(t, c, q, mergedAt("m4in", "t2"))
		step(t, c, q, circuit.StepTests, func(a contracts.RunnerAction) any { return passedTree("m1", "t2") })
		reviewer := step(t, c, q, "review", func(a contracts.RunnerAction) any {
			out := delivered("m1", a.Agent.SessionID)
			out.Findings = []contracts.Finding{{Severity: "blocker", Title: "The merge drops the CLI flags"}}
			return out
		})
		require.NotNil(t, reviewer.Agent)
		assert.Equal(t, "findings", reviewer.Agent.Output)
		assert.Equal(t, "adversary@1", reviewer.Agent.PromptRef)
		assert.NotEmpty(t, reviewer.Agent.SessionID)
		assert.NotNil(t, reviewer.Workspace.Integration)
		view := get(t, c, id)
		assert.Equal(t, "m1", view.Executions[len(view.Executions)-1].TargetCommit, "the reviewer reviews the candidate")
		in := view.IdeaIntegration
		assert.Equal(t, contracts.IntegrationOpFailed, in.Status)
		assert.Contains(t, in.Reason, "check review has findings on the candidate m1")
		assert.Contains(t, in.Diagnostics, "The merge drops the CLI flags")
		assert.Equal(t, contracts.TaskDelivered, view.Status)
		noWork(t, q)
	})
}

// An idea that adds nothing to the target ends the operation without a
// candidate; a merge in conflict waits to be resolved, its conflicts kept;
// an idea that moved makes the operation stale; and what is not a conflict
// fails it with the diagnostic, no agent involved. The lease is given back
// in every case and the target did not move.
func TestIntegrationWithoutCandidate(t *testing.T) {
	cases := []struct {
		name       string
		out        contracts.IntegrationPrepareOutput
		status     string
		checkpoint string
		event      string
	}{
		{"no changes", contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeNoChanges, IdeaTip: "s1", TargetTip: "s1",
			Reason: "la idea ya está contenida en main"}, contracts.IntegrationOpNoChanges, contracts.CheckpointCompleted, contracts.ReasonNoChanges},
		{"conflicts", contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: "refs/heads/forge/integrations/IO-1", IdeaTip: "s1",
			TargetTip: "m4in", Worktree: "/w/candidate", Reason: "2 conflictos", Diagnostics: "CONFLICT (content): Merge conflict in a.go",
			Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"}, {Path: "logo.png", Kind: contracts.ConflictBinary, Code: "UU"}}},
			contracts.IntegrationOpResolving, "", contracts.ReasonConflicts},
		{"idea moved", contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeIdeaMoved, IdeaTip: "zz", Reason: "la rama de la idea se movió"},
			contracts.IntegrationOpStale, "", contracts.ReasonIdeaMoved},
		{"operational error", contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeOperationalError, IdeaTip: "s1", TargetTip: "m4in",
			Reason: "git no pudo fusionar", Diagnostics: "fatal: refusing to merge unrelated histories"}, contracts.IntegrationOpFailed, "", contracts.ReasonIntegrationFail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, q, pubs, ins, id := readyTask(t, false)
			prepareIO1(t, c, id)
			preparation(t, c, q, tc.out)
			view := get(t, c, id)
			in := view.IdeaIntegration
			assert.Equal(t, tc.status, in.Status)
			assert.Equal(t, tc.checkpoint, in.Checkpoint)
			assert.Equal(t, tc.out.Reason, in.Reason)
			assert.Equal(t, tc.out.Diagnostics, in.Diagnostics)
			assert.Equal(t, tc.out.Conflicts, in.Conflicts)
			assert.Empty(t, in.Candidate)
			assert.Equal(t, contracts.TaskDelivered, view.Status)
			events := eventsOf(view, contracts.EventIntegration)
			require.NotEmpty(t, events)
			assert.Equal(t, tc.event, events[len(events)-1].Reason)
			assert.Equal(t, []string{tc.status + "/" + tc.checkpoint}, ins.statuses())
			assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
			_, gated := workflow.FindEvidence(view.Checks, "unit-tests", workflow.ScopeIntegration, "")
			assert.False(t, gated, "no gate ran")
			noWork(t, q)
		})
	}
}

// The integration needs an idea finalized at the tip the platform recorded,
// and the branch of the idea free; a failure to run its preparation, or to
// record a step, fails the operation and leaves the task as it is.
func TestIntegrationPreconditionsAndFailures(t *testing.T) {
	t.Run("not ready", func(t *testing.T) {
		c, q := setup(t)
		task, err := c.Create(context.Background(), finalizeTask(integrationFlow(false)))
		require.NoError(t, err)
		_, err = c.PrepareIntegration(context.Background(), task.ID, circuit.IntegrationRequest{OperationID: "IO-1", Target: "main"})
		assert.ErrorIs(t, err, circuit.ErrConflict)
		legacy, err := c.Create(context.Background(), devTask(3))
		require.NoError(t, err)
		_, err = c.PrepareIntegration(context.Background(), legacy.ID, circuit.IntegrationRequest{OperationID: "IO-1", Target: "main"})
		assert.ErrorIs(t, err, circuit.ErrInvalid)
		_, err = c.PrepareIntegration(context.Background(), "T-none", circuit.IntegrationRequest{OperationID: "IO-1", Target: "main"})
		assert.ErrorIs(t, err, circuit.ErrNotFound)
		_ = q
	})
	t.Run("invalid request", func(t *testing.T) {
		c, _, _, _, id := readyTask(t, false)
		for _, req := range []circuit.IntegrationRequest{
			{OperationID: "IO/1", Target: "main"},
			{OperationID: "IO-1", Target: "HEAD"},
			{OperationID: "IO-1", Target: "bad name"},
		} {
			_, err := c.PrepareIntegration(context.Background(), id, req)
			assert.ErrorIs(t, err, circuit.ErrInvalid, "%+v", req)
		}
		_, err := c.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: "IO-1", Target: "main", IdeaTip: "other"})
		assert.ErrorIs(t, err, circuit.ErrConflict, "the idea is ready at another tip")
	})
	t.Run("lease held", func(t *testing.T) {
		c, q, pubs, _, id := readyTask(t, false)
		pubs.other = true
		_, err := c.PrepareIntegration(context.Background(), id, circuit.IntegrationRequest{OperationID: "IO-1", Target: "main"})
		assert.ErrorIs(t, err, circuit.ErrConflict)
		assert.Nil(t, get(t, c, id).IdeaIntegration)
		noWork(t, q)
	})
	t.Run("the runner fails", func(t *testing.T) {
		c, q, pubs, ins, id := readyTask(t, false)
		prepareIO1(t, c, id)
		lease, _ := claimFor(t, q, "r1", caps("opus", "haiku"))
		sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, ErrorKind: "workspace"}
		require.NoError(t, q.Fail(context.Background(), sub))
		require.NoError(t, c.FailureRecorded(context.Background(), sub, "the candidate worktree belongs to another repository"))
		view := get(t, c, id)
		assert.Equal(t, contracts.IntegrationOpFailed, view.IdeaIntegration.Status)
		assert.Equal(t, "integration_prepare failed: workspace", view.IdeaIntegration.Reason)
		assert.Equal(t, "the candidate worktree belongs to another repository", view.IdeaIntegration.Diagnostics)
		assert.Equal(t, contracts.TaskDelivered, view.Status, "the task is not blocked")
		assert.Empty(t, view.BlockedReason)
		assert.Equal(t, []string{"failed/"}, ins.statuses())
		assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
	})
	t.Run("the platform cannot record the candidate", func(t *testing.T) {
		c, q, pubs, ins, id := readyTask(t, false)
		prepareIO1(t, c, id)
		ins.fail = errors.New("database down")
		preparation(t, c, q, mergedAt("b4se", "t1"))
		in := get(t, c, id).IdeaIntegration
		assert.Equal(t, contracts.IntegrationOpFailed, in.Status)
		assert.Contains(t, in.Reason, "the platform could not record it")
		assert.Equal(t, "database down", in.Diagnostics)
		assert.Equal(t, []string{"failed/candidate_created"}, ins.statuses())
		assert.Equal(t, []string{"IB-1/IO-1"}, pubs.released)
		noWork(t, q)
	})
}

// The integration survives a restart of the server: the result of the
// preparation queued before it is applied after it.
func TestIntegrationSurvivesARestart(t *testing.T) {
	c, q, _, _, id := readyTask(t, false)
	store := circuit.NewMemStore()
	require.NoError(t, c.Restore(context.Background(), store))
	prepareIO1(t, c, id)

	restored := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restored.Restore(context.Background(), store))
	ins := &fakeIntegrations{}
	restored.SetIntegrations(ins)
	lease, action := claimFor(t, q, "r1", caps("opus", "haiku"))
	require.NotNil(t, action.IntegrationPrepare)
	complete(t, restored, q, lease, mergedAt("b4se", "t1"))
	view := get(t, restored, id)
	assert.Equal(t, contracts.IntegrationOpReady, view.IdeaIntegration.Status, view.IdeaIntegration.Reason)
	raw, err := json.Marshal(view.Executions)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "integration_prepare")
}
