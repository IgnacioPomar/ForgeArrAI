package planning

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// Roles of the calls of a task. The role is not stored in the task: it comes
// from the step of the pinned flow the call ran.
const (
	roleExecutor  = "executor"
	roleAdversary = "adversary"
	roleResolver  = "resolver"
	roleReporter  = "reporter"
)

// stepRole deduces the role of an execution: the conflict resolver by its
// kind, an adversary by the step of the pinned flow whose output is
// findings, any other agent as executor (also a step the flow no longer
// knows, or a task without a pinned flow).
func stepRole(flow *contracts.FlowRef, kind, stepID string) string {
	if kind == contracts.KindResolveConflicts {
		return roleResolver
	}
	if kind == contracts.KindTaskReport {
		return roleReporter
	}
	if flow == nil || len(flow.Definition) == 0 {
		return roleExecutor
	}
	def, err := workflowdef.Parse(flow.Definition)
	if err != nil {
		return roleExecutor
	}
	if step, _, ok := def.Step(stepID); ok && step.Kind == workflowdef.KindAgent && step.Output == workflowdef.OutputFindings {
		return roleAdversary
	}
	return roleExecutor
}

// recordExecutionResult writes the llm_calls or command_runs row of the execution
// of a task whose result was accepted. Like closing the attempt, the record
// is supplementary: a failure is logged and never undoes the result.
func (s *Service) recordExecutionResult(ctx context.Context, executionID, workItemID string, output json.RawMessage) {
	s.recordExecutionExecution(ctx, executionID, workItemID, output, nil)
}

// recordExecutionFailure does the same for the failure of an execution. A failed
// agent writes its call even without metrics (cost NULL), and a failed tool
// its command with the error kind as outcome.
func (s *Service) recordExecutionFailure(ctx context.Context, executionID string, sub work.FailureSubmission) {
	s.recordExecutionExecution(ctx, executionID, sub.WorkItemID, nil, &sub)
}

func (s *Service) recordExecutionExecution(ctx context.Context, executionID, workItemID string, output json.RawMessage, fail *work.FailureSubmission) {
	if s.executions == nil || s.queue == nil {
		return
	}
	if err := s.writeExecutionExecution(ctx, executionID, workItemID, output, fail); err != nil {
		s.log.Warn("task call not recorded", "task_id", executionID, "work_item_id", workItemID, "error", err)
	}
}

func (s *Service) writeExecutionExecution(ctx context.Context, executionID, workItemID string, output json.RawMessage, fail *work.FailureSubmission) error {
	view, err := s.executions.Get(ctx, executionID)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(view.Attempts, func(e contracts.AttemptView) bool { return e.WorkItemID == workItemID })
	if idx < 0 {
		return nil
	}
	ex := view.Attempts[idx]
	if ex.Kind != "agent" && ex.Kind != "tool" && ex.Kind != contracts.KindResolveConflicts && ex.Kind != contracts.KindTaskReport {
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
	flow, err := s.executions.PinnedFlow(executionID)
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
		if err := recordLLMCall(ctx, q, view, flow, ex, idx, *a, run, action, output, fail, now); err != nil {
			return err
		}
		if ex.Kind == contracts.KindTaskReport && fail == nil && reportApplied(view, ex, output) {
			if err := recordTaskReport(ctx, q, view, ex, *a, output, now); err != nil {
				return err
			}
		}
		// Earlier attempts that never reported (a lease that expired) end with it.
		return s.closeStaleCalls(ctx, q, workItemID, a.LeaseAttempt, contracts.RunFailed, errLeaseLost)
	})
}

// recordCommandRun writes the command_runs row of a tool execution from its
// ToolOutput (or, if it failed without one, from the spec it was given).
func recordCommandRun(ctx context.Context, q *db.Queries, view contracts.ExecutionView, ex contracts.AttemptView, a db.StepAttempt, spec *contracts.ToolSpec, output json.RawMessage, fail *work.FailureSubmission, now time.Time) error {
	p := db.InsertCommandRunParams{
		StoryID: view.StoryID, ExecutionID: view.ID, RunID: a.RunID, StepAttemptID: a.ID, WorkItemID: a.WorkItemID, LeaseAttempt: a.LeaseAttempt,
		StepID: ex.StepID, TaskID: ex.Task, OperationID: ex.Operation, StartedAt: a.StartedAt, EndedAt: &now,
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

// executionCallFacts is what the lease of a task step says about its call, known
// before the call runs: its role and phase, who it asks, the prompt and
// session it carries and whether it asks to resume that session. The
// runner resumes on a correction, on the answer of a person and on any
// attempt after the first lease.
type executionCallFacts struct {
	role, phase, provider, model string
	promptRef, promptSha         string
	sessionID                    string
	wantResume                   bool
	leaseAttempt                 int32
	humanReply                   bool   // the session goes on after a person answered
	skills                       string // the skills of the instructions the runner applied
}

func executionFacts(flow *contracts.FlowRef, ex contracts.AttemptView, a db.StepAttempt, run db.Run, action contracts.RunnerAction) executionCallFacts {
	f := executionCallFacts{
		role: stepRole(flow, ex.Kind, ex.StepID), phase: "implementation", provider: run.Provider,
		promptRef: ex.PromptRef, promptSha: ex.PromptSha256, wantResume: a.LeaseAttempt > 1, leaseAttempt: a.LeaseAttempt,
	}
	if ex.Kind == contracts.KindResolveConflicts || ex.Operation != "" {
		f.phase = "integration"
	}
	if ex.Kind == contracts.KindTaskReport {
		if spec := action.TaskReport; spec != nil {
			f.model, f.sessionID = spec.Model, spec.SessionID
			f.promptRef, f.promptSha = orDefault(f.promptRef, spec.PromptRef), orDefault(f.promptSha, spec.PromptSha256)
		}
		return f
	}
	if ex.Kind == contracts.KindResolveConflicts {
		if spec := action.ResolveConflicts; spec != nil {
			f.model, f.sessionID = spec.Model, spec.SessionID
			f.promptRef, f.promptSha = orDefault(f.promptRef, spec.PromptRef), orDefault(f.promptSha, spec.PromptSha256)
		}
		return f
	}
	if spec := action.Agent; spec != nil {
		f.model, f.sessionID = spec.Model, spec.SessionID
		f.promptRef, f.promptSha = orDefault(f.promptRef, spec.PromptRef), orDefault(f.promptSha, spec.PromptSha256)
		f.wantResume = f.wantResume || spec.Resume
		f.humanReply = spec.HumanReply != ""
		if spec.AgentType != "" {
			f.provider = spec.AgentType
		}
	}
	return f
}

// skillRef lists the skills applied to the call: those of its instructions,
// once the runner confirmed it applied them, or, without them, the one an adversary or a reporter was sent, the prompt of its
// step.
func (f executionCallFacts) skillRef() string {
	if f.skills != "" {
		return f.skills
	}
	if f.role == roleAdversary || f.role == roleReporter {
		return f.promptRef
	}
	return ""
}

// sourceOfExecution is what a step of a task read: the plan it implements (the
// story, for a task of a plan that predates versions). Sent tells whether its
// text went in the prompt: a resumed session already had it.
func sourceOfExecution(run db.Run, sent bool) json.RawMessage {
	src := callSource{Kind: "plan", Version: deref32(run.PlanVersion), Sent: sent}
	if run.PlanVersion == nil {
		src = callSource{Kind: "idea", Version: run.StoryVersion, Sent: sent}
	}
	raw, _ := json.Marshal(src)
	return raw
}

// executionCallLinks finds the calls the call of an execution is tied to: the one
// it continues (the latest that spoke in the session it asks to resume) and
// the one it answers (the execution whose failure or findings it corrects, or
// the one that stopped to ask a person). Either may not exist.
func executionCallLinks(ctx context.Context, q *db.Queries, view contracts.ExecutionView, ex contracts.AttemptView, idx int, f executionCallFacts, before time.Time) (previous, responds *int64, err error) {
	// A later attempt of the same work item resumes the session of the one before
	// (the one whose lease was lost): that is the call it continues.
	if f.wantResume && f.sessionID != "" && f.leaseAttempt > 1 {
		id, err := q.LatestLLMCallBeforeAttempt(ctx, db.LatestLLMCallBeforeAttemptParams{WorkItemID: ex.WorkItemID, LeaseAttempt: f.leaseAttempt})
		if err == nil {
			previous = &id
		} else if !store.IsNoRows(err) {
			return nil, nil, err
		}
	}
	if previous == nil && f.wantResume && f.sessionID != "" && view.StoryID != "" {
		storyID := view.StoryID
		id, err := q.LatestLLMCallBySession(ctx, db.LatestLLMCallBySessionParams{StoryID: &storyID, SessionID: f.sessionID, WorkItemID: ex.WorkItemID, Before: before})
		if err == nil {
			previous = &id
		} else if !store.IsNoRows(err) {
			return nil, nil, err
		}
	}
	answered := ex.FeedbackFrom
	if answered == "" && f.humanReply {
		answered = ex.StepID
	}
	for i := idx - 1; i >= 0 && answered != ""; i-- {
		p := view.Attempts[i]
		if p.Task != ex.Task || p.Operation != ex.Operation || p.StepID != answered {
			continue
		}
		id, err := q.LatestLLMCallByWorkItem(ctx, p.WorkItemID)
		if err == nil {
			responds = &id
			break
		} else if !store.IsNoRows(err) {
			return nil, nil, err
		}
	}
	return previous, responds, nil
}

// startExecutionCall registers the call of an agent or resolver step as running
// when its work item is leased, and closes the calls that earlier attempts of
// the work item left running (the lease expired). It is idempotent by lease.
// Tool steps are commands, not calls, and register nothing.
func (s *Service) startExecutionCall(ctx context.Context, executionID string, lease *work.Lease) error {
	if s.executions == nil || lease.Attempt <= 0 {
		return nil
	}
	view, err := s.executions.Get(ctx, executionID)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(view.Attempts, func(e contracts.AttemptView) bool { return e.WorkItemID == lease.WorkItemID })
	if idx < 0 {
		return nil
	}
	ex := view.Attempts[idx]
	if ex.Kind != "agent" && ex.Kind != contracts.KindResolveConflicts && ex.Kind != contracts.KindTaskReport {
		return nil
	}
	var action contracts.RunnerAction
	_ = json.Unmarshal(lease.Payload, &action)
	flow, err := s.executions.PinnedFlow(executionID)
	if err != nil {
		flow = nil
	}
	return s.tx(ctx, func(q *db.Queries) error {
		a, err := s.registerStepAttempt(ctx, q, lease.WorkItemID, lease.Attempt)
		if err != nil || a == nil {
			return err
		}
		if err := s.closeStaleCalls(ctx, q, lease.WorkItemID, a.LeaseAttempt, contracts.RunFailed, errLeaseLost); err != nil {
			return err
		}
		run, err := q.GetRun(ctx, a.RunID)
		if err != nil {
			return err
		}
		f := executionFacts(flow, ex, *a, run, action)
		previous, responds, err := executionCallLinks(ctx, q, view, ex, idx, f, a.StartedAt)
		if err != nil {
			return err
		}
		round := int32(ex.Round)
		p := db.InsertRunningLLMCallParams{
			ExecutionID: view.ID, RunID: &a.RunID, StepAttemptID: &a.ID, WorkItemID: a.WorkItemID, LeaseAttempt: a.LeaseAttempt,
			Phase: f.phase, Role: f.role, StepID: ex.StepID, TaskID: ex.Task, OperationID: ex.Operation, Round: &round,
			Provider: f.provider, Model: f.model, StartedAt: a.StartedAt, CreatedAt: s.now(),
			AgentSessionID: f.sessionID, PreviousCallID: previous, PromptRef: f.promptRef, SkillRef: f.skillRef(),
			SourceRef: sourceOfExecution(run, !f.wantResume), RespondsToCallID: responds,
		}
		if view.StoryID != "" {
			p.StoryID = &view.StoryID
		}
		_, err = q.InsertRunningLLMCall(ctx, p)
		return err
	})
}

// orphanedCallEnd says whether the call of a work item is orphaned at now, and
// how it ends. It is not while the item waits in the queue or its lease is
// alive (a step of the same task still running). Otherwise nobody will close
// it: cancelled if the user asked to cancel the work item, lost if not. A
// finished item (its result was accepted) is never cancelled, whatever was
// asked afterwards.
func orphanedCallEnd(item work.WorkItem, now time.Time) (status, errorKind string, orphaned bool) {
	switch {
	case item.Status == work.ItemReady, item.Status == work.ItemLeased && now.Before(item.LeaseExpiresAt):
		return "", "", false
	case item.CancelRequested && item.Status != work.ItemDone:
		return contracts.RunCancelled, "cancelled", true
	}
	return contracts.RunFailed, errLeaseLost, true
}

// closeExecutionCalls closes the calls of an ended task that are still running
// and that no runner holds any more: their work item was cancelled or failed
// without a report, or its lease expired. A call whose lease is alive (an
// integration step of the same task) is left alone.
func (s *Service) closeExecutionCalls(ctx context.Context, view contracts.ExecutionView) {
	if s.queue == nil {
		return
	}
	for _, ex := range view.Attempts {
		if ex.Kind != "agent" && ex.Kind != contracts.KindResolveConflicts && ex.Kind != contracts.KindTaskReport {
			continue
		}
		item, err := s.queue.Get(ctx, ex.WorkItemID)
		if err != nil {
			continue
		}
		status, kind, orphaned := orphanedCallEnd(item, s.now())
		if !orphaned {
			continue
		}
		if err := s.closeStaleCalls(ctx, s.q(), ex.WorkItemID, math.MaxInt32, status, kind); err != nil {
			s.log.Warn("running task call not closed", "task_id", view.ID, "work_item_id", ex.WorkItemID, "error", err)
		}
	}
}

// recordLLMCall writes the llm_calls row of an agent or resolve_conflicts
// execution, with the role the pinned flow gives its step: it closes the row
// that startExecutionCall registered as running, or writes it whole when there is
// none. The references hold what the call received: the prompt template (ref
// and hash), the session, the versions of idea and plan, and the execution it
// corrects.
func recordLLMCall(ctx context.Context, q *db.Queries, view contracts.ExecutionView, flow *contracts.FlowRef, ex contracts.AttemptView, idx int, a db.StepAttempt, run db.Run, action contracts.RunnerAction, output json.RawMessage, fail *work.FailureSubmission, now time.Time) error {
	f := executionFacts(flow, ex, a, run, action)
	role, promptRef, sha := f.role, f.promptRef, f.promptSha
	refs := map[string]any{"idea_version": run.StoryVersion, "task_round": ex.Round, "attempt_number": a.Number}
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
			if p := view.Attempts[i]; p.StepID == ex.FeedbackFrom && p.Task == ex.Task && p.Operation == ex.Operation {
				refs["feedback_work_item_id"] = p.WorkItemID
				break
			}
		}
	}
	c := db.InsertLLMCallParams{
		ExecutionID: view.ID, RunID: &a.RunID, StepAttemptID: &a.ID, WorkItemID: a.WorkItemID, LeaseAttempt: a.LeaseAttempt,
		Phase: f.phase, Role: role, StepID: ex.StepID, TaskID: ex.Task, OperationID: ex.Operation, Provider: f.provider, Model: f.model,
		StartedAt: a.StartedAt, EndedAt: &now, CreatedAt: now,
	}
	if view.StoryID != "" {
		c.StoryID = &view.StoryID
	}
	round := int32(ex.Round)
	c.Round = &round
	var m callMetrics
	// How the call reached the provider. A runner that sends no Invocation is
	// deduced from what it was asked: it resumed if it was told to.
	info := callInfo{SessionID: f.sessionID, Resumed: f.wantResume, PromptSent: promptSentOf(f.wantResume)}
	if ex.Kind == contracts.KindTaskReport {
		if spec := action.TaskReport; spec != nil {
			refs["session_id"], refs["task_id"], refs["subtasks"] = spec.SessionID, spec.TaskID, len(spec.Subtasks)
		}
		if fail == nil {
			var out contracts.TaskReportOutput
			_ = json.Unmarshal(output, &out)
			m = metricsOfRun(out.Metrics)
			if out.Model != "" {
				c.Model = out.Model
			}
			info = executionCallInfo(out.Invocation, out.SessionID, info)
		}
	} else if ex.Kind == contracts.KindResolveConflicts {
		if spec := action.ResolveConflicts; spec != nil {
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
			info = executionCallInfo(out.Invocation, out.SessionID, info)
		}
	} else {
		applied := ""
		if spec := action.Agent; spec != nil {
			refs["session_id"], refs["resume"] = spec.SessionID, spec.Resume
			if spec.TestedCommit != "" {
				refs["tested_commit"] = spec.TestedCommit
			}
			if spec.TaskBase != "" {
				refs["unit_base"] = spec.TaskBase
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
			info = executionCallInfo(out.Invocation, out.SessionID, info)
			applied = out.InstructionsSha256
		} else {
			var failed contracts.FailureMetrics
			if json.Unmarshal(fail.Metrics, &failed) == nil {
				applied = failed.InstructionsSha256
			}
		}
		// Only what the runner confirms is recorded: one that does not know
		// the instructions, or failed before the CLI ran, applied none.
		if applied != "" {
			refs["instructions_sha256"] = applied
			if spec := action.Agent; spec != nil {
				f.skills = spec.Instructions.SkillRefs()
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
		if _, err := q.GetSkillBlob(ctx, sha); err == nil {
			c.PromptSha256 = &sha
		} else if !store.IsNoRows(err) {
			return err
		}
	}
	c.AgentSessionID, c.Resumed, c.Fallback, c.PromptSent = info.SessionID, info.Resumed, info.Fallback, info.PromptSent
	c.PromptRef, c.SkillRef = promptRef, f.skillRef()
	c.SourceRef = sourceOfExecution(run, info.PromptSent == contracts.PromptSentFull)
	linkFacts := f
	linkFacts.sessionID = info.SessionID
	var err error
	if c.PreviousCallID, c.RespondsToCallID, err = executionCallLinks(ctx, q, view, ex, idx, linkFacts, a.StartedAt); err != nil {
		return err
	}
	// A call that fell back to a new session continues nothing: the link the
	// running row took from the session it asked for is dropped.
	if c.ClearPrevious = info.Fallback && !info.Resumed; c.ClearPrevious {
		c.PreviousCallID = nil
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

// executionCallInfo reads how an agent or resolver result reached the provider:
// from its Invocation, or (a runner that sends none) from what it was asked.
func executionCallInfo(inv *contracts.Invocation, sessionID string, asked callInfo) callInfo {
	if inv == nil {
		if sessionID != "" {
			asked.SessionID = sessionID
		}
		return asked
	}
	return infoOfInvocation(inv, sessionID, "", "")
}

// reportApplied tells whether the circuit, which is told of a result before
// planning, took output as the report of the Task of ex: ex is the latest call
// for that Task and the Task is reported with that text. A late result it
// ignored (that of a superseded execution) is not a report of the Task.
func reportApplied(view contracts.ExecutionView, ex contracts.AttemptView, output json.RawMessage) bool {
	var out contracts.TaskReportOutput
	if json.Unmarshal(output, &out) != nil {
		return false
	}
	latest := ""
	for _, a := range view.Attempts {
		if a.Kind == contracts.KindTaskReport && a.Task == ex.Task {
			latest = a.WorkItemID
		}
	}
	pt := view.ParentTask(ex.Task)
	return latest == ex.WorkItemID && pt != nil && pt.ReportStatus == contracts.TaskReportDone &&
		pt.ReportMD == strings.TrimSpace(out.ReportMD)
}

// recordTaskReport keeps the report the reporter wrote for the Task of ex in
// implementation_reports, linked to the Task and to the run of the execution.
// The circuit keeps it in the Task too; only a report it applied is stored
// (reportApplied), and one that comes empty is not kept.
func recordTaskReport(ctx context.Context, q *db.Queries, view contracts.ExecutionView, ex contracts.AttemptView, a db.StepAttempt, output json.RawMessage, now time.Time) error {
	var out contracts.TaskReportOutput
	if json.Unmarshal(output, &out) != nil || strings.TrimSpace(out.ReportMD) == "" || view.StoryID == "" {
		return nil
	}
	task := ex.Task
	return q.InsertTaskReport(ctx, db.InsertTaskReportParams{ID: newID("IR"), StoryID: view.StoryID, RunID: a.RunID, TaskID: &task,
		Outcome: contracts.ReportDelivered, ContentMd: strings.TrimSpace(out.ReportMD), CreatedAt: now})
}
