package circuit_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/work"
	"dor/pkg/contracts"
)

const haiku = "claude-haiku-5-5"

// budgetExecution is a task of one unit whose pinned selection gives it $3 and 40
// minutes, cut at 100 % when enforce is on.
func budgetExecution(sel *contracts.SelectionSnapshot) contracts.CreateExecutionRequest {
	req := devExecution(9)
	req.Model = haiku
	req.Tasks = []contracts.ExecutionTask{{ID: "a", Title: "A", Spec: "a", Model: haiku, Effort: "low", Selection: sel}}
	return req
}

func budgetSnapshot(enforce bool) *contracts.SelectionSnapshot {
	return &contracts.SelectionSnapshot{
		TaskSelection: contracts.TaskSelection{Model: haiku, Effort: "low", Budget: contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}, Status: contracts.SelectionReady},
		BudgetEnforce: enforce, Thresholds: []float64{0.5, 0.8, 1.0},
	}
}

func budgetCaps() []string {
	return append(caps(haiku), contracts.CapabilityBudgetCap, contracts.CapabilityDisallowTools, contracts.CapabilityEffort)
}

// spending is a delivery that reports its cost and the models it used.
func spending(commit, session string, usd float64, models ...string) contracts.AgentOutput {
	out := delivered(commit, session)
	ms := int64(60000)
	out.CostUSD, out.DurationMS, out.ModelsUsed = &usd, &ms, models
	return out
}

func budgetEventsOf(v contracts.ExecutionView, kind string) []contracts.TaskBudgetEvent {
	var out []contracts.TaskBudgetEvent
	for _, e := range v.BudgetEvents {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func thresholdsOf(v contracts.ExecutionView) []float64 {
	var out []float64
	for _, e := range budgetEventsOf(v, contracts.BudgetThreshold) {
		if e.Dimension == contracts.BudgetCost {
			out = append(out, e.Threshold)
		}
	}
	return out
}

// The cost of the deliveries and corrections of a unit adds up: the 50 and
// 80 % thresholds are emitted once each; at 100 % the correction is not
// launched and the task waits for a person, who must extend the budget to
// resume it. The correction held back then runs with the new balance.
func TestBudgetThresholdsPauseAndExtension(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, budgetExecution(budgetSnapshot(true)))
	require.NoError(t, err)

	all := budgetCaps()
	round := func(commit string, usd float64) contracts.RunnerAction {
		lease, action := claimFor(t, q, "r1", all)
		require.NotNil(t, action.Agent)
		complete(t, c, q, lease, spending(commit, action.Agent.SessionID, usd, haiku))
		lease, _ = claimFor(t, q, "r1", all)
		complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, commit))
		return action
	}
	round("c1", 1.6)
	got := get(t, c, execution.ID)
	assert.Equal(t, []float64{0.5}, thresholdsOf(got))
	second := round("c2", 1.0)
	assert.InDelta(t, 1.4, second.Agent.Enforcement.MaxBudgetUSD, 1e-9, "the correction gets the balance")
	got = get(t, c, execution.ID)
	assert.Equal(t, []float64{0.5, 0.8}, thresholdsOf(got))
	round("c3", 0.5)

	got = get(t, c, execution.ID)
	assert.Equal(t, []float64{0.5, 0.8, 1.0}, thresholdsOf(got))
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	require.NotNil(t, got.Pause)
	assert.Equal(t, contracts.PauseLimit, got.Pause.Reason)
	assert.Equal(t, "implement", got.Pause.StepID)
	require.NotNil(t, got.Pause.Budget)
	assert.Equal(t, contracts.BudgetCost, got.Pause.Budget.Dimension)
	assert.InDelta(t, 3.1, got.Pause.Budget.SpentUSD, 1e-9)
	require.NotNil(t, got.Pause.Budget.Resume, "the correction held back")
	assert.Equal(t, "tests", got.Pause.Budget.Resume.From)
	assert.Equal(t, "c3", got.Pause.Budget.Resume.TestedCommit)
	assert.Contains(t, got.BlockedReason, "budget of the unit ran out")
	require.Len(t, budgetEventsOf(got, contracts.BudgetPaused), 1)
	require.NotNil(t, got.Tasks[0].Budget)
	assert.True(t, got.Tasks[0].Budget.Enforced)
	assert.True(t, got.Tasks[0].Budget.Exhausted)
	_, err = q.ClaimFor(ctx, "r1", all)
	assert.ErrorIs(t, err, work.ErrNoWork, "no invocation without balance")

	// A retry needs an extension that leaves a balance.
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry})
	assert.ErrorIs(t, err, circuit.ErrInvalid)
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: &contracts.BudgetExtension{ExtraUSD: 0.05}})
	assert.ErrorIs(t, err, circuit.ErrInvalid, "$3.05 does not cover $3.10")
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: &contracts.BudgetExtension{ExtraUSD: -1, ExtraMinutes: 5}})
	assert.ErrorIs(t, err, circuit.ErrInvalid)

	got, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Note: "worth it",
		Budget: &contracts.BudgetExtension{ExtraUSD: 2, Author: "ana"}})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionCorrecting, got.Status)
	ext := budgetEventsOf(got, contracts.BudgetExtended)
	require.Len(t, ext, 1)
	assert.Equal(t, "ana", ext[0].Author)
	assert.Equal(t, "worth it", ext[0].Reason)
	assert.Equal(t, 2.0, ext[0].ExtraUSD)
	assert.Equal(t, 5.0, ext[0].LimitUSD)
	assert.Equal(t, 5.0, got.Tasks[0].Budget.LimitUSD)
	assert.False(t, got.Tasks[0].Budget.Exhausted)

	lease, action := claimFor(t, q, "r1", all)
	require.NotNil(t, action.Agent)
	assert.True(t, action.Agent.Resume)
	assert.Equal(t, "c3", action.Agent.TestedCommit)
	assert.Contains(t, action.Agent.Diagnostics, "FAIL", "the correction that was held back")
	assert.InDelta(t, 1.9, action.Agent.Enforcement.MaxBudgetUSD, 1e-9, "the balance after the extension")

	// The thresholds count again against the extended limit.
	complete(t, c, q, lease, spending("c4", action.Agent.SessionID, 0.1, haiku))
	got = get(t, c, execution.ID)
	assert.Equal(t, []float64{0.5, 0.8, 1.0, 0.5}, thresholdsOf(got))
	lease, _ = claimFor(t, q, "r1", all)
	complete(t, c, q, lease, tested(contracts.OutcomeTestsPassed, "c4"))
	got = get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionTestsGreen, got.Status)
	assert.Empty(t, budgetEventsOf(got, contracts.BudgetViolation))
}

// An invocation the runner stopped at its cost cap or time limit pauses the
// task on the WIP commit the runner left; the extension resumes the session
// of the agent there.
func TestBudgetStoppedInvocationResumesOnTheWIPCommit(t *testing.T) {
	for _, tc := range []struct {
		name, kind, dim string
		metrics         contracts.FailureMetrics
	}{
		{"cost cap", "budget_exhausted", contracts.BudgetCost, contracts.FailureMetrics{CostUSD: ptr(3.0), DurationMS: 60000, WIPCommit: "wip1", TaskBase: "base0"}},
		// The CLI estimate stopped it a little before the balance of the circuit.
		{"cost cap with a cent left", "budget_exhausted", contracts.BudgetCost, contracts.FailureMetrics{CostUSD: ptr(2.9), DurationMS: 60000, WIPCommit: "wip1", TaskBase: "base0"}},
		{"time limit", "time_limit", contracts.BudgetTime, contracts.FailureMetrics{CostCapUSD: 0, DurationMS: 2400000, WIPCommit: "wip1", TaskBase: "base0"}},
		// The CLI reported a duration below the limit it was killed at.
		{"time limit with seconds left", "time_limit", contracts.BudgetTime, contracts.FailureMetrics{CostUSD: ptr(0.1), DurationMS: 2370000, WIPCommit: "wip1", TaskBase: "base0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, q := setup(t)
			ctx := context.Background()
			execution, err := c.Create(ctx, budgetExecution(budgetSnapshot(true)))
			require.NoError(t, err)
			all := budgetCaps()
			lease, first := claimFor(t, q, "r1", all)
			raw, err := json.Marshal(tc.metrics)
			require.NoError(t, err)
			sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: tc.kind, Metrics: raw}
			require.NoError(t, q.Fail(ctx, sub))
			require.NoError(t, c.FailureRecorded(ctx, sub, "stopped"))

			got := get(t, c, execution.ID)
			assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status, "not a failure: the budget ran out")
			require.NotNil(t, got.Pause)
			require.NotNil(t, got.Pause.Budget)
			assert.Equal(t, tc.dim, got.Pause.Budget.Dimension)
			assert.Equal(t, "wip1", got.Pause.Commit)
			assert.Equal(t, "base0", got.Tasks[0].BaseCommit)
			assert.Equal(t, contracts.TaskWaiting, got.Tasks[0].Status)
			assert.Equal(t, "RUNNING", flowStatus(t, got)["implement"])
			paused := budgetEventsOf(got, contracts.BudgetPaused)
			require.Len(t, paused, 1)
			assert.Equal(t, lease.WorkItemID, paused[0].WorkItemID)

			// Only an extension of the limit that ran out resumes it, even when
			// the other one would leave a balance.
			wrong, ext := &contracts.BudgetExtension{ExtraMinutes: 10}, &contracts.BudgetExtension{ExtraUSD: 1}
			if tc.dim == contracts.BudgetTime {
				wrong, ext = ext, wrong
			}
			_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: wrong})
			assert.ErrorIs(t, err, circuit.ErrInvalid, "the extension must add to the %s budget", tc.dim)
			assert.Equal(t, contracts.ExecutionWaitingHuman, get(t, c, execution.ID).Status)
			got, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: ext})
			require.NoError(t, err)
			assert.Equal(t, contracts.ExecutionImplementing, got.Status)

			lease, action := claimFor(t, q, "r1", all)
			require.NotNil(t, action.Agent)
			assert.True(t, action.Agent.Resume)
			assert.Equal(t, first.Agent.SessionID, action.Agent.SessionID, "the session of the agent that was stopped")
			assert.Equal(t, "wip1", action.Agent.TestedCommit)
			assert.Equal(t, "wip1", lease.InputGitCommit)
			assert.Equal(t, "base0", action.Agent.TaskBase)
			assert.Contains(t, action.Agent.HumanReply, "extended")
			assert.Contains(t, action.Agent.HumanReply, "wip1")
			complete(t, c, q, lease, spending("c1", action.Agent.SessionID, 0.2, haiku))
			assert.Equal(t, contracts.ExecutionTesting, get(t, c, execution.ID).Status)
		})
	}
}

// A legacy unit is never cut and emits no thresholds: it only records what
// it spent. With budget.enforce off the thresholds are emitted but nothing
// is cut.
func TestBudgetIsNotCutForLegacyOrUnenforcedTasks(t *testing.T) {
	for _, tc := range []struct {
		name       string
		sel        *contracts.SelectionSnapshot
		thresholds []float64
	}{
		{"no snapshot", nil, nil},
		{"run as planned", &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{Model: haiku, Status: contracts.SelectionLegacy}, Legacy: true, BudgetEnforce: true}, nil},
		{"legacy with limits it does not enforce", &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{Model: haiku, Budget: contracts.TaskBudget{MaxCostUSD: 3, MaxMinutes: 40}, Status: contracts.SelectionLegacy}, Legacy: true}, nil},
		{"enforce off", budgetSnapshot(false), []float64{0.5, 0.8, 1.0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, q := setup(t)
			ctx := context.Background()
			execution, err := c.Create(ctx, budgetExecution(tc.sel))
			require.NoError(t, err)
			all := budgetCaps()
			for i, commit := range []string{"c1", "c2"} {
				lease, action := claimFor(t, q, "r1", all)
				require.NotNil(t, action.Agent, "round %d: the correction runs", i+1)
				complete(t, c, q, lease, spending(commit, action.Agent.SessionID, 5, haiku, "claude-opus-5-5"))
				lease, _ = claimFor(t, q, "r1", all)
				complete(t, c, q, lease, tested(contracts.OutcomeTestsFailed, commit))
			}
			got := get(t, c, execution.ID)
			assert.Equal(t, contracts.ExecutionCorrecting, got.Status)
			assert.Equal(t, tc.thresholds, thresholdsOf(got))
			assert.Empty(t, budgetEventsOf(got, contracts.BudgetPaused))
			require.NotNil(t, got.Tasks[0].Budget)
			assert.Equal(t, 10.0, got.Tasks[0].Budget.SpentUSD, "the consumption is recorded")
			assert.False(t, got.Tasks[0].Budget.Enforced)
			assert.Equal(t, tc.thresholds != nil, got.Tasks[0].Budget.Exhausted, "spent, but not cut")
			if tc.sel == nil || tc.sel.Legacy {
				assert.Empty(t, got.BudgetEvents)
			}
		})
	}
}

// The models an invocation used are checked afterwards against the
// selection when it delegated: the model of the unit (also with a dated
// suffix) and, when subagents are allowed, the subagent models. Without
// delegation the other models are the auxiliary ones of the CLI. A
// violation raises a finding on the task and an event; nothing stops it.
func TestBudgetDetectsDisallowedSubagentModels(t *testing.T) {
	const sonnet, opus = "claude-sonnet-5-5", "claude-opus-5-5"
	for _, tc := range []struct {
		name        string
		taskModel   string // "" is haiku
		subagents   bool
		allowed     []string
		delegations int
		used        []string // models_used: the whole run
		streamed    []string // subagent_models: the subagents, from the stream
		violations  []string // nil: no violation; empty: a banned delegation
	}{
		{"main model only", "", false, nil, 0, []string{haiku}, nil, nil},
		{"dated suffix", "", true, nil, 1, []string{haiku + "-20261001"}, []string{haiku + "-20261001"}, nil},
		{"auxiliary model of the CLI without delegation", sonnet, false, nil, 0, []string{sonnet, haiku}, nil, nil},
		// The CLI summarized with haiku while every subagent ran on sonnet.
		{"auxiliary model of the CLI during a delegation", sonnet, true, []string{sonnet}, 1, []string{sonnet, haiku}, []string{sonnet}, nil},
		{"subagent outside the list, from the stream", sonnet, true, []string{sonnet}, 1, []string{sonnet, haiku, opus}, []string{opus}, []string{opus}},
		{"subagent with subagents off", "", false, nil, 1, []string{haiku, sonnet}, []string{sonnet}, []string{sonnet}},
		// With subagents banned no subagent model is allowed, the one of the
		// unit included.
		{"delegation banned, same model", "", false, nil, 2, []string{haiku}, []string{haiku}, []string{haiku}},
		{"delegation banned, fallback with the main model only", "", false, nil, 2, []string{haiku}, nil, []string{}},
		// A subagent inherits the model of the unit, which the list leaves out.
		{"subagent inheriting the unit model outside the list", sonnet, true, []string{haiku}, 1, []string{sonnet}, []string{sonnet}, []string{sonnet}},
		// An empty list: subagents may only inherit the model of the unit.
		{"empty list: inheriting the unit model", sonnet, true, nil, 1, []string{sonnet}, []string{sonnet}, nil},
		{"empty list: another model", sonnet, true, nil, 1, []string{sonnet, opus}, []string{opus}, []string{opus}},
		{"allowed subagent", "", true, []string{sonnet}, 1, []string{haiku, sonnet}, []string{sonnet}, nil},
		// No subagent event in the stream: models_used is the fallback.
		{"fallback to models_used: allowed", "", true, []string{sonnet}, 1, []string{haiku, sonnet}, nil, nil},
		{"fallback to models_used: outside the list", "", true, []string{sonnet}, 1, []string{haiku, opus}, nil, []string{opus}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, q := setup(t)
			ctx := context.Background()
			sel := budgetSnapshot(true)
			sel.Delegation = contracts.PolicyDelegation{AllowSubagents: tc.subagents, AllowedSubagentModels: tc.allowed}
			req := budgetExecution(sel)
			if tc.taskModel != "" {
				req.Tasks[0].Model, sel.Model, req.Model = tc.taskModel, tc.taskModel, tc.taskModel
			}
			execution, err := c.Create(ctx, req)
			require.NoError(t, err)
			lease, action := claimFor(t, q, "r1", append(budgetCaps(), contracts.ModelCapability(contracts.CapabilityImplement, sonnet)))
			out := spending("c1", action.Agent.SessionID, 0.1, tc.used...)
			out.Delegations, out.SubagentModels = tc.delegations, tc.streamed
			complete(t, c, q, lease, out)
			got := get(t, c, execution.ID)
			v := budgetEventsOf(got, contracts.BudgetViolation)
			if tc.violations == nil {
				assert.Empty(t, v)
				assert.Empty(t, got.Findings)
				assert.Empty(t, eventsOf(got, contracts.EventSelectionViolation))
				return
			}
			require.Len(t, v, 1)
			assert.Equal(t, len(tc.violations), len(v[0].Models))
			for _, m := range tc.violations {
				assert.Contains(t, v[0].Models, m)
			}
			assert.Equal(t, "implement", v[0].StepID)
			assert.Equal(t, lease.WorkItemID, v[0].WorkItemID)
			// What the run was compared with: the subagent models of the
			// selection; with the fallback, also the model of the main agent.
			taskModel := req.Tasks[0].Model
			want := tc.allowed
			if !tc.subagents {
				want = nil
			} else if len(want) == 0 {
				want = []string{taskModel}
			}
			if tc.streamed == nil && !slices.Contains(want, taskModel) {
				want = append([]string{taskModel}, want...)
			}
			assert.ElementsMatch(t, want, v[0].Allowed)
			assert.Equal(t, 1, got.Tasks[0].Budget.Violations)

			require.Len(t, got.Findings, 1, "a finding on the task")
			f := got.Findings[0]
			assert.Equal(t, contracts.FindingSelectionPolicy, f.Source)
			assert.Equal(t, "should", f.Severity)
			assert.Equal(t, "a", f.Task)
			assert.Equal(t, "implement", f.StepID)
			assert.Equal(t, lease.WorkItemID, f.WorkItemID)
			assert.Contains(t, f.Title, "implement")
			if tc.streamed != nil && len(want) > 0 {
				assert.Contains(t, f.Detail, "Allowed subagent models: "+strings.Join(want, ", ")+".", "the finding says what the policy allows, no more")
			}
			for _, m := range tc.violations {
				assert.Contains(t, f.Detail, m)
			}
			ev := eventsOf(got, contracts.EventSelectionViolation)
			require.Len(t, ev, 1)
			assert.Equal(t, "a", ev[0].Task)
			assert.Equal(t, "implement", ev[0].StepID)
			assert.Equal(t, v[0].Reason, ev[0].Reason)
			if !tc.subagents {
				assert.Contains(t, f.Detail, "does not allow them", "a banned delegation")
			}
			assert.Equal(t, contracts.ExecutionTesting, got.Status, "a violation does not stop the task")
		})
	}
}

// A run that fails for another reason and leaves the budget of the unit
// spent pauses the task for budget with its real error, not as a budget
// stop: no WIP commit is claimed and the extension recovers the failed run.
func TestBudgetFailureThatSpendsTheBalanceKeepsItsError(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, budgetExecution(budgetSnapshot(true)))
	require.NoError(t, err)
	all := budgetCaps()
	lease, first := claimFor(t, q, "r1", all)
	metrics, err := json.Marshal(contracts.FailureMetrics{CostUSD: ptr(3.0), DurationMS: 60000, TaskBase: "base0"})
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "agent_delivery_invalid", Metrics: metrics}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "the agent did not create a new commit"))

	got := get(t, c, execution.ID)
	assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
	require.NotNil(t, got.Pause)
	require.NotNil(t, got.Pause.Budget)
	assert.Equal(t, contracts.BudgetCost, got.Pause.Budget.Dimension)
	assert.Nil(t, got.Pause.Budget.Resume, "the session is not resumed as if the budget had stopped it")
	require.NotNil(t, got.Pause.Budget.Failure)
	assert.Equal(t, contracts.BudgetFailure{WorkItemID: lease.WorkItemID, ErrorKind: "agent_delivery_invalid", Message: "the agent did not create a new commit"}, *got.Pause.Budget.Failure)
	assert.Contains(t, got.Pause.Message, "agent_delivery_invalid: the agent did not create a new commit")
	assert.NotContains(t, got.Pause.Message, "runner stopped")
	assert.Equal(t, "base0", got.Tasks[0].BaseCommit)
	assert.Equal(t, "FAILED", flowStatus(t, got)["implement"])
	_, err = q.ClaimFor(ctx, "r1", all)
	assert.ErrorIs(t, err, work.ErrNoWork)

	got, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: &contracts.BudgetExtension{ExtraUSD: 1}})
	require.NoError(t, err)
	assert.Equal(t, contracts.ExecutionImplementing, got.Status)
	_, action := claimFor(t, q, "r1", all)
	require.NotNil(t, action.Agent)
	assert.True(t, action.Agent.Recovery, "the failed run is recovered")
	assert.Equal(t, first.Agent.SessionID, action.Agent.SessionID)
	assert.Empty(t, action.Agent.HumanReply, "no claim that the budget stopped it")
	require.NotNil(t, action.Agent.Enforcement)
	assert.InDelta(t, 1.0, action.Agent.Enforcement.MaxBudgetUSD, 1e-9)
}

// recordingStore keeps the budget events handed to every save.
type recordingStore struct {
	*circuit.MemStore
	events []contracts.TaskBudgetEvent
}

func (s *recordingStore) Save(ctx context.Context, rec circuit.Record) error {
	s.events = append(s.events, rec.BudgetEvents...)
	return s.MemStore.Save(ctx, rec)
}

// The store receives each budget event once, with the save of the
// transition that produced it, also after a restore.
func TestBudgetEventsReachTheStoreOnce(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	store := &recordingStore{MemStore: circuit.NewMemStore()}
	require.NoError(t, c.Restore(ctx, store))
	execution, err := c.Create(ctx, budgetExecution(budgetSnapshot(true)))
	require.NoError(t, err)
	lease, action := claimFor(t, q, "r1", budgetCaps())
	complete(t, c, q, lease, spending("c1", action.Agent.SessionID, 3, haiku))
	require.Len(t, store.events, 3, "the 50, 80 and 100 % thresholds")

	restored := circuit.New(q, func() time.Time { return t0 })
	require.NoError(t, restored.Restore(ctx, store))
	lease, _ = claimFor(t, q, "r1", budgetCaps())
	complete(t, restored, q, lease, tested(contracts.OutcomeTestsFailed, "c1"))
	got := get(t, restored, execution.ID)
	require.NotNil(t, got.Pause)
	require.NotNil(t, got.Pause.Budget, "the restored task knows what the unit spent")
	require.Len(t, store.events, 4, "the pause, and nothing saved twice")
	for i, e := range store.events {
		assert.Equal(t, i+1, e.Seq)
	}
	assert.Equal(t, contracts.BudgetPaused, store.events[3].Kind)
}

// An extension only answers a pause for budget.
func TestBudgetExtensionOnlyAnswersABudgetPause(t *testing.T) {
	c, q := setup(t)
	ctx := context.Background()
	execution, err := c.Create(ctx, budgetExecution(budgetSnapshot(true)))
	require.NoError(t, err)
	lease, action := claimFor(t, q, "r1", budgetCaps())
	complete(t, c, q, lease, asks("c0", action.Agent.SessionID, "Which port?"))
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Answers: []string{"8080"}, Budget: &contracts.BudgetExtension{ExtraUSD: 1}})
	assert.ErrorIs(t, err, circuit.ErrInvalid)
	_, err = c.Respond(ctx, execution.ID, contracts.ExecutionHumanResponse{Answers: []string{"8080"}})
	require.NoError(t, err)
}

// failurePause leaves a task paused for budget by a run that failed with
// agent_failed after spending what metrics say, on a queue whose store the
// test can change.
func failurePause(t *testing.T, metrics contracts.FailureMetrics) (*circuit.Circuit, *work.Queue, *work.MemStore, string, string) {
	t.Helper()
	store := work.NewMemStore()
	q := work.New(store, func() time.Time { return t0 }, time.Minute)
	c := circuit.New(q, func() time.Time { return t0 })
	ctx := context.Background()
	execution, err := c.Create(ctx, budgetExecution(budgetSnapshot(true)))
	require.NoError(t, err)
	lease, _ := claimFor(t, q, "r1", budgetCaps())
	raw, err := json.Marshal(metrics)
	require.NoError(t, err)
	sub := work.FailureSubmission{WorkItemID: lease.WorkItemID, RunnerID: "r1", Attempt: lease.Attempt, ErrorKind: "agent_failed", Metrics: raw}
	require.NoError(t, q.Fail(ctx, sub))
	require.NoError(t, c.FailureRecorded(ctx, sub, "claude exited with code 1"))
	got := get(t, c, execution.ID)
	require.NotNil(t, got.Pause)
	require.NotNil(t, got.Pause.Budget)
	require.NotNil(t, got.Pause.Budget.Failure)
	return c, q, store, execution.ID, lease.WorkItemID
}

// A non-budget failure that uses up the minutes of the unit pauses for its
// time budget: only extra minutes resume it, and the recovery gets them.
func TestBudgetFailureThatSpendsTheMinutesNeedsExtraMinutes(t *testing.T) {
	c, q, _, id, item := failurePause(t, contracts.FailureMetrics{CostUSD: ptr(0.5), DurationMS: 40 * 60000})
	ctx := context.Background()
	got := get(t, c, id)
	assert.Equal(t, contracts.BudgetTime, got.Pause.Budget.Dimension)
	assert.Equal(t, "agent_failed", got.Pause.Budget.Failure.ErrorKind)
	assert.Contains(t, got.Pause.Message, "claude exited with code 1")

	_, err := c.Respond(ctx, id, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: &contracts.BudgetExtension{ExtraUSD: 5}})
	assert.ErrorIs(t, err, circuit.ErrInvalid, "money does not extend the time")
	assert.Equal(t, contracts.ExecutionWaitingHuman, get(t, c, id).Status)

	_, err = c.Respond(ctx, id, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: &contracts.BudgetExtension{ExtraMinutes: 10}})
	require.NoError(t, err)
	lease, action := claimFor(t, q, "r1", budgetCaps())
	assert.Equal(t, "recovery:"+item, get(t, c, id).Attempts[1].FeedbackFrom)
	assert.NotEqual(t, item, lease.WorkItemID)
	require.True(t, action.Agent.Recovery)
	assert.Equal(t, 600, action.Agent.Enforcement.TimeoutSeconds, "the ten extra minutes")
}

// The extension of a pause whose failed run can no longer be recovered is
// refused before anything changes: the pause stays as it was and no
// extension is recorded.
func TestBudgetFailurePauseKeepsItselfWhenTheRunCannotBeRecovered(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func(*work.WorkItem)
	}{
		{"the item was cancelled", func(it *work.WorkItem) { it.CancelRequested = true }},
		{"the run is active again", func(it *work.WorkItem) { it.Status = work.ItemReady }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, store, id, item := failurePause(t, contracts.FailureMetrics{CostUSD: ptr(3.0), DurationMS: 60000})
			ctx := context.Background()
			before := get(t, c, id)
			require.NoError(t, store.Update(ctx, item, func(it *work.WorkItem) error { tc.spoil(it); return nil }))

			_, err := c.Respond(ctx, id, contracts.ExecutionHumanResponse{Decision: contracts.DecisionRetry, Budget: &contracts.BudgetExtension{ExtraUSD: 1}})
			assert.ErrorIs(t, err, circuit.ErrConflict)
			got := get(t, c, id)
			assert.Equal(t, contracts.ExecutionWaitingHuman, got.Status)
			assert.Equal(t, before.Pause, got.Pause, "the same pause")
			assert.Equal(t, before.PauseHistory, got.PauseHistory)
			assert.Empty(t, budgetEventsOf(got, contracts.BudgetExtended))
			assert.Len(t, got.Attempts, 1, "nothing queued")
		})
	}
}
