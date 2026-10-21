package planning

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// Roles of the calls of a task. The role is not stored in the task: it comes
// from the step of the pinned flow the call ran.
const (
	roleExecutor  = "executor"
	roleAdversary = "adversary"
	roleResolver  = "resolver"
)

// stepRole deduces the role of an execution: the conflict resolver by its
// kind, an adversary by the step of the pinned flow whose output is
// findings, any other agent as executor (also a step the flow no longer
// knows, or a task without a pinned flow).
func stepRole(flow *contracts.FlowRef, kind, stepID string) string {
	if kind == contracts.KindResolveConflicts {
		return roleResolver
	}
	if flow == nil || len(flow.Definition) == 0 {
		return roleExecutor
	}
	def, err := workflow.Parse(flow.Definition)
	if err != nil {
		return roleExecutor
	}
	if step, _, ok := def.Step(stepID); ok && step.Kind == workflow.KindAgent && step.Output == workflow.OutputFindings {
		return roleAdversary
	}
	return roleExecutor
}

// recordTaskResult writes the llm_calls or command_runs row of the execution
// of a task whose result was accepted. Like closing the attempt, the record
// is supplementary: a failure is logged and never undoes the result.
func (s *Service) recordTaskResult(ctx context.Context, taskID, workItemID string, output json.RawMessage) {
	s.recordTaskExecution(ctx, taskID, workItemID, output, nil)
}

// recordTaskFailure does the same for the failure of an execution. A failed
// agent writes its call even without metrics (cost NULL), and a failed tool
// its command with the error kind as outcome.
func (s *Service) recordTaskFailure(ctx context.Context, taskID string, sub work.FailureSubmission) {
	s.recordTaskExecution(ctx, taskID, sub.WorkItemID, nil, &sub)
}

func (s *Service) recordTaskExecution(ctx context.Context, taskID, workItemID string, output json.RawMessage, fail *work.FailureSubmission) {
	if s.tasks == nil || s.queue == nil {
		return
	}
	if err := s.writeTaskExecution(ctx, taskID, workItemID, output, fail); err != nil {
		s.log.Warn("task call not recorded", "task_id", taskID, "work_item_id", workItemID, "error", err)
	}
}

func (s *Service) writeTaskExecution(ctx context.Context, taskID, workItemID string, output json.RawMessage, fail *work.FailureSubmission) error {
	view, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(view.Executions, func(e contracts.ExecutionView) bool { return e.WorkItemID == workItemID })
	if idx < 0 {
		return nil
	}
	ex := view.Executions[idx]
	if ex.Kind != "agent" && ex.Kind != "tool" && ex.Kind != contracts.KindResolveConflicts {
		return nil
	}
	item, err := s.queue.Get(ctx, workItemID)
	if err != nil {
		return err
	}
	// A failure may come without its attempt (the queue accepts 0): the item
	// keeps the lease it failed, which Fail does not advance.
	lease := item.AttemptCount
	if fail != nil && fail.Attempt > 0 {
		lease = fail.Attempt
	}
	var action contracts.RunnerAction
	_ = json.Unmarshal(item.Payload, &action)
	flow, err := s.tasks.PinnedFlow(taskID)
	if err != nil {
		flow = nil
	}
	return s.tx(ctx, func(q *db.Queries) error {
		a, err := s.registerStepAttempt(ctx, q, workItemID, lease)
		if err != nil || a == nil {
			return err
		}
		now := s.now()
		if ex.Kind == "tool" {
			return recordCommandRun(ctx, q, view, ex, *a, action.Tool, output, fail, now)
		}
		run, err := q.GetRun(ctx, a.RunID)
		if err != nil {
			return err
		}
		return recordLLMCall(ctx, q, view, flow, ex, idx, *a, run, action, output, fail, now)
	})
}

// recordCommandRun writes the command_runs row of a tool execution from its
// ToolOutput (or, if it failed without one, from the spec it was given).
func recordCommandRun(ctx context.Context, q *db.Queries, view contracts.TaskView, ex contracts.ExecutionView, a db.StepAttempt, spec *contracts.ToolSpec, output json.RawMessage, fail *work.FailureSubmission, now time.Time) error {
	p := db.InsertCommandRunParams{
		IdeaID: view.IdeaID, TaskID: view.ID, RunID: a.RunID, StepAttemptID: a.ID, WorkItemID: a.WorkItemID, LeaseAttempt: a.LeaseAttempt,
		StepID: ex.StepID, UnitID: ex.Unit, OperationID: ex.Operation, StartedAt: a.StartedAt, EndedAt: &now,
	}
	if spec != nil {
		p.Command, p.Dir, p.TargetCommit = strings.Join(spec.Command, " "), spec.Dir, spec.TargetCommit
	}
	if fail != nil {
		p.Outcome = fail.ErrorKind
		return q.InsertCommandRun(ctx, p)
	}
	var out contracts.ToolOutput
	if err := json.Unmarshal(output, &out); err != nil {
		// The command ran, whatever it reported: keep the row, without result.
		p.Outcome = "unreadable_output"
		return q.InsertCommandRun(ctx, p)
	}
	code := int32(out.ExitCode)
	p.ExitCode, p.Outcome, p.Classification, p.Diagnostic = &code, out.Outcome, out.Classification, out.Diagnostic
	if len(out.Command) > 0 {
		p.Command = strings.Join(out.Command, " ")
	}
	if out.TargetCommit != "" {
		p.TargetCommit = out.TargetCommit
	}
	if !out.StartedAt.IsZero() {
		p.StartedAt = out.StartedAt
	}
	if !out.EndedAt.IsZero() {
		p.EndedAt = &out.EndedAt
	}
	return q.InsertCommandRun(ctx, p)
}

// recordLLMCall writes the llm_calls row of an agent or resolve_conflicts
// execution, with the role the pinned flow gives its step. The references
// hold what the call received: the prompt template (ref and hash), the
// session, the versions of idea and plan, and the execution it corrects.
func recordLLMCall(ctx context.Context, q *db.Queries, view contracts.TaskView, flow *contracts.FlowRef, ex contracts.ExecutionView, idx int, a db.StepAttempt, run db.Run, action contracts.RunnerAction, output json.RawMessage, fail *work.FailureSubmission, now time.Time) error {
	role := stepRole(flow, ex.Kind, ex.StepID)
	phase := "implementation"
	if ex.Kind == contracts.KindResolveConflicts || ex.Operation != "" {
		phase = "integration"
	}
	refs := map[string]any{"idea_version": run.IdeaVersion, "task_round": ex.Round, "attempt_number": a.Number}
	if run.PlanVersion != nil {
		refs["plan_version"] = *run.PlanVersion
	}
	if flow != nil {
		refs["flow_id"], refs["flow_version"] = flow.FlowID, flow.Version
	}
	if ex.TargetCommit != "" {
		refs["target_commit"] = ex.TargetCommit
	}
	if ex.FeedbackFrom != "" {
		refs["feedback_from"] = ex.FeedbackFrom
		// The execution whose failure or findings this one corrects: the
		// latest earlier run of that step in the same unit.
		for i := idx - 1; i >= 0; i-- {
			if p := view.Executions[i]; p.StepID == ex.FeedbackFrom && p.Unit == ex.Unit && p.Operation == ex.Operation {
				refs["feedback_work_item_id"] = p.WorkItemID
				break
			}
		}
	}
	c := db.InsertLLMCallParams{
		TaskID: view.ID, RunID: &a.RunID, StepAttemptID: &a.ID, WorkItemID: a.WorkItemID, LeaseAttempt: a.LeaseAttempt,
		Phase: phase, Role: role, StepID: ex.StepID, UnitID: ex.Unit, OperationID: ex.Operation, Provider: run.Provider,
		StartedAt: a.StartedAt, EndedAt: &now, CreatedAt: now,
	}
	if view.IdeaID != "" {
		c.IdeaID = &view.IdeaID
	}
	round := int32(ex.Round)
	c.Round = &round
	promptRef, sha := ex.PromptRef, ex.PromptSha256
	var m callMetrics
	if ex.Kind == contracts.KindResolveConflicts {
		if spec := action.ResolveConflicts; spec != nil {
			c.Model = spec.Model
			promptRef, sha = orDefault(promptRef, spec.PromptRef), orDefault(sha, spec.PromptSha256)
			refs["session_id"], refs["strategy"], refs["resolver_attempt"] = spec.SessionID, spec.Strategy, spec.Attempt
		}
		if fail == nil {
			var out contracts.ResolveConflictsOutput
			// An unreadable output still is a call: it is kept without metrics.
			_ = json.Unmarshal(output, &out)
			m = callMetrics{CostUSD: out.CostUSD, DurationMS: out.DurationMS, NumTurns: out.NumTurns, Usage: out.Usage, Estimate: out.Estimate}
			if out.Model != "" {
				c.Model, m.ModelsUsed = out.Model, []string{out.Model}
			}
		}
	} else {
		if spec := action.Agent; spec != nil {
			c.Model = spec.Model
			promptRef, sha = orDefault(promptRef, spec.PromptRef), orDefault(sha, spec.PromptSha256)
			if spec.AgentType != "" {
				c.Provider = spec.AgentType
			}
			refs["session_id"], refs["resume"] = spec.SessionID, spec.Resume
			if spec.TestedCommit != "" {
				refs["tested_commit"] = spec.TestedCommit
			}
			if spec.UnitBase != "" {
				refs["unit_base"] = spec.UnitBase
			}
			if spec.HumanReply != "" {
				refs["human_reply"] = true
			}
		}
		if fail == nil {
			var out contracts.AgentOutput
			// An unreadable output still is a call: it is kept without metrics.
			_ = json.Unmarshal(output, &out)
			m = callMetrics{CostUSD: out.CostUSD, DurationMS: out.DurationMS, NumTurns: out.NumTurns, Usage: out.Usage, ModelUsage: out.ModelUsage, ModelsUsed: out.ModelsUsed, Estimate: out.Estimate}
			if role == roleAdversary {
				n := int32(len(out.Findings))
				c.FindingsCount = &n
			}
			if out.SessionID != "" {
				refs["session_id"] = out.SessionID
			}
		}
	}
	c.Status = contracts.RunSucceeded
	if fail != nil {
		// Whatever the failure sent (nothing, if the CLI never started): the
		// attempt is a call that failed, as in plan, review and elaborate.
		m = metricsOfFailure(fail.Metrics)
		c.Status, c.ErrorKind = contracts.RunFailed, fail.ErrorKind
		if fail.ErrorKind == "cancelled" {
			c.Status = contracts.RunCancelled
		}
	}
	if promptRef != "" {
		refs["prompt_ref"] = promptRef
	}
	if sha != "" {
		refs["prompt_sha256"] = sha
		// A hash the library does not know stays in the references only.
		if _, err := q.GetPromptBlob(ctx, sha); err == nil {
			c.PromptSha256 = &sha
		} else if !store.IsNoRows(err) {
			return err
		}
	}
	if c.ModelsUsed = m.ModelsUsed; len(c.ModelsUsed) == 0 && c.Model != "" {
		c.ModelsUsed = []string{c.Model}
	}
	c.CostUsd, c.DurationMs, c.Usage, c.ModelUsage = m.CostUSD, m.DurationMS, m.Usage, m.ModelUsage
	if m.NumTurns != nil {
		n := int32(*m.NumTurns)
		c.NumTurns = &n
	}
	t := tokensFromUsage(m.Usage, m.ModelUsage)
	c.InputTokens, c.OutputTokens, c.CacheReadTokens, c.CacheCreationTokens = t.Input, t.Output, t.CacheRead, t.CacheCreation
	if m.Estimate != nil {
		in, out := m.Estimate.InputTokens, m.Estimate.OutputTokens
		c.EstInputTokens, c.EstOutputTokens, c.EstMethod = &in, &out, m.Estimate.Method
	}
	c.InputRefs, _ = json.Marshal(refs)
	return q.InsertLLMCall(ctx, c)
}
