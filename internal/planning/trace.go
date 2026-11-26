package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// StoryTrace gathers what the platform called and ran for an idea since the
// traceability exists: calls and commands with their totals, the groupings,
// the deviations and, apart, the runs that predate it (only their total).
func (s *Service) StoryTrace(ctx context.Context, storyID string, f contracts.TraceFilter) (contracts.StoryTraceView, error) {
	q := s.q()
	if _, err := q.GetStory(ctx, storyID); store.IsNoRows(err) {
		return contracts.StoryTraceView{}, ErrNotFound
	} else if err != nil {
		return contracts.StoryTraceView{}, err
	}
	calls, err := q.ListLLMCallsByStory(ctx, &storyID)
	if err != nil {
		return contracts.StoryTraceView{}, err
	}
	cmds, err := q.ListCommandRunsByStory(ctx, storyID)
	if err != nil {
		return contracts.StoryTraceView{}, err
	}
	events, err := q.ListTaskBudgetEventsByStory(ctx, storyID)
	if err != nil {
		return contracts.StoryTraceView{}, err
	}
	view, err := s.buildTrace(ctx, q, storyID, f, calls, cmds, events)
	view.StoryID = storyID
	return view, err
}

// ExecutionTrace is StoryTrace for one task, plus the plan it implements.
func (s *Service) ExecutionTrace(ctx context.Context, executionID string, f contracts.TraceFilter) (contracts.ExecutionTraceView, error) {
	q := s.q()
	storyID, err := q.GetExecutionStory(ctx, executionID)
	if store.IsNoRows(err) && s.executions != nil {
		// A task that has not run yet has no row of its own in the store.
		var tv contracts.ExecutionView
		if tv, err = s.executions.Get(ctx, executionID); err == nil {
			storyID = tv.StoryID
		} else if errors.Is(err, circuit.ErrNotFound) {
			return contracts.ExecutionTraceView{}, ErrNotFound
		}
	} else if store.IsNoRows(err) {
		return contracts.ExecutionTraceView{}, ErrNotFound
	}
	if err != nil {
		return contracts.ExecutionTraceView{}, err
	}
	f.ExecutionID = executionID
	calls, err := q.ListLLMCallsByExecution(ctx, executionID)
	if err != nil {
		return contracts.ExecutionTraceView{}, err
	}
	cmds, err := q.ListCommandRunsByExecution(ctx, executionID)
	if err != nil {
		return contracts.ExecutionTraceView{}, err
	}
	events, err := q.ListTaskBudgetEvents(ctx, executionID)
	if err != nil {
		return contracts.ExecutionTraceView{}, err
	}
	view, err := s.buildTrace(ctx, q, storyID, f, calls, cmds, events)
	if err != nil {
		return view, err
	}
	view.StoryID, view.ExecutionID = storyID, executionID
	view.Plan, err = s.executionPlan(ctx, q, storyID, executionID, s.executionTaskIDs(ctx, executionID, calls, cmds))
	return view, err
}

// PromptBlob is a template or schema of the library, by hash.
func (s *Service) PromptBlob(ctx context.Context, sha string) (contracts.PromptBlobView, error) {
	b, err := s.q().GetSkillBlob(ctx, sha)
	if store.IsNoRows(err) {
		return contracts.PromptBlobView{}, ErrNotFound
	}
	if err != nil {
		return contracts.PromptBlobView{}, err
	}
	return contracts.PromptBlobView{SHA256: b.Sha256, Name: b.Name, Content: b.Content}, nil
}

// executionTaskIDs are the units a task runs: the ones of its view and, if it has
// none, the ones its calls and commands name. They come from all of them: the
// filters of the request do not change the plan.
func (s *Service) executionTaskIDs(ctx context.Context, executionID string, calls []db.LlmCall, cmds []db.CommandRun) map[string]bool {
	ids := map[string]bool{}
	if s.executions != nil {
		if tv, err := s.executions.Get(ctx, executionID); err == nil {
			for _, u := range tv.Tasks {
				ids[u.ID] = true
			}
		}
	}
	if len(ids) == 0 {
		for _, c := range calls {
			if c.TaskID != "" {
				ids[c.TaskID] = true
			}
		}
		for _, c := range cmds {
			if c.TaskID != "" {
				ids[c.TaskID] = true
			}
		}
	}
	return ids
}

// executionPlan is the plan a task implements: the summary of the approved plan of
// its idea with only the units the task runs, or the specification of a task
// without idea.
func (s *Service) executionPlan(ctx context.Context, q *db.Queries, storyID, executionID string, taskIDs map[string]bool) (*contracts.TracePlan, error) {
	plan := &contracts.TracePlan{StoryID: storyID}
	var req contracts.CreateExecutionRequest
	if raw, err := q.GetExecutionReq(ctx, executionID); err == nil {
		_ = contracts.DecodeStoredRequest(raw, &req)
	} else if !store.IsNoRows(err) {
		return nil, err
	}
	plan.Spec = req.Spec
	if storyID == "" {
		return plan, nil
	}
	story, err := q.GetStory(ctx, storyID)
	if err != nil {
		return nil, err
	}
	if story.ApprovedPlanVersion == nil {
		return plan, nil
	}
	pv, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: storyID, Version: *story.ApprovedPlanVersion})
	if store.IsNoRows(err) {
		return plan, nil
	}
	if err != nil {
		return nil, err
	}
	v := int(pv.Version)
	plan.PlanVersion, plan.Summary = &v, pv.Summary
	var tasks []contracts.PlanTask
	if len(pv.Tasks) > 0 {
		_ = json.Unmarshal(pv.Tasks, &tasks)
	}
	for _, u := range contracts.PlanLeaves(tasks) {
		if !taskIDs[u.ID] {
			continue
		}
		plan.Tasks = append(plan.Tasks, contracts.TracePlanTask{ID: u.ID, Title: u.Title, Goal: u.Goal, ScopeMD: u.ScopeMarkdown, Assessment: u.Assessment})
	}
	return plan, nil
}

func callMatches(c db.LlmCall, f contracts.TraceFilter) bool {
	return (f.ExecutionID == "" || c.ExecutionID == f.ExecutionID) && (f.Phase == "" || c.Phase == f.Phase) && (f.Role == "" || c.Role == f.Role)
}

// commandPhase is the phase of a command: the integration operations run
// their own tool steps, the rest belong to the development.
func commandPhase(c db.CommandRun) string {
	if c.OperationID != "" {
		return "integration"
	}
	return "implementation"
}

func commandMatches(c db.CommandRun, f contracts.TraceFilter) bool {
	// A command is made by no role.
	return f.Role == "" && !f.Pending && (f.ExecutionID == "" || c.ExecutionID == f.ExecutionID) && (f.Phase == "" || commandPhase(c) == f.Phase)
}

func i32int(p *int32) *int {
	if p == nil {
		return nil
	}
	v := int(*p)
	return &v
}

func attemptTranscript(executionID string, attemptID *int64, runID string) string {
	if attemptID != nil && executionID != "" {
		return fmt.Sprintf("/api/v1/executions/%s/attempts/%d/transcript", executionID, *attemptID)
	}
	return fmt.Sprintf("/api/v1/runs/%s/transcript", runID)
}

// callTokens are the tokens of one call: the combined value is the one of the
// CLI when it exists and the estimate otherwise.
func callTokens(c db.LlmCall) contracts.TraceTokens {
	v := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	pick := func(cli, est *int64) int64 {
		if cli != nil {
			return *cli
		}
		return v(est)
	}
	t := contracts.TraceTokens{
		CLIInput: v(c.InputTokens), CLIOutput: v(c.OutputTokens), CacheRead: v(c.CacheReadTokens), CacheCreation: v(c.CacheCreationTokens),
		EstInput: v(c.EstInputTokens), EstOutput: v(c.EstOutputTokens),
		Input: pick(c.InputTokens, c.EstInputTokens), Output: pick(c.OutputTokens, c.EstOutputTokens),
	}
	if (c.InputTokens == nil || c.OutputTokens == nil) && c.EstMethod != "" {
		t.EstimatedCalls = 1
	}
	return t
}

func addTokens(a *contracts.TraceTokens, b contracts.TraceTokens) {
	a.CLIInput += b.CLIInput
	a.CLIOutput += b.CLIOutput
	a.CacheRead += b.CacheRead
	a.CacheCreation += b.CacheCreation
	a.EstInput += b.EstInput
	a.EstOutput += b.EstOutput
	a.Input += b.Input
	a.Output += b.Output
	a.EstimatedCalls += b.EstimatedCalls
}

func traceCall(c db.LlmCall) contracts.TraceCall {
	// A call still running has no run yet: it is created with the result.
	runID, runLink := "", ""
	if c.RunID != nil {
		runID, runLink = *c.RunID, "/api/v1/runs/"+*c.RunID
	}
	tc := contracts.TraceCall{
		Kind: contracts.TraceKindCall, ID: c.ID, ExecutionID: c.ExecutionID, RunID: runID, StepAttemptID: c.StepAttemptID, WorkItemID: c.WorkItemID, LeaseAttempt: int(c.LeaseAttempt),
		Phase: c.Phase, Role: c.Role, StepID: c.StepID, TaskID: c.TaskID, OperationID: c.OperationID, Round: i32int(c.Round),
		Provider: c.Provider, Model: c.Model, ModelsUsed: c.ModelsUsed, Status: c.Status, ErrorKind: c.ErrorKind, CostUSD: c.CostUsd,
		NumTurns: i32int(c.NumTurns), DurationMS: c.DurationMs, StartedAt: c.StartedAt, EndedAt: c.EndedAt, Usage: c.Usage, ModelUsage: c.ModelUsage,
		Tokens: callTokens(c), CLIReported: c.InputTokens != nil || c.OutputTokens != nil, EstMethod: c.EstMethod,
		InputRefs: c.InputRefs, FindingsCount: i32int(c.FindingsCount),
		Links:   contracts.TraceLinks{Transcript: attemptTranscript(c.ExecutionID, c.StepAttemptID, runID), Run: runLink},
		Session: c.AgentSessionID, PreviousCallID: c.PreviousCallID, Resumed: c.Resumed, Fallback: c.Fallback, PromptSent: c.PromptSent,
		PromptRef: c.PromptRef, SkillRef: c.SkillRef, RespondsToCallID: c.RespondsToCallID,
	}
	if c.StoryID != nil {
		tc.StoryID = *c.StoryID
		tc.Source = traceSource(*c.StoryID, c.SourceRef)
	}
	if c.PromptSha256 != nil {
		tc.PromptSha256 = *c.PromptSha256
		tc.Links.Prompt = "/api/v1/skill-blobs/" + *c.PromptSha256
	}
	return tc
}

func traceCommand(c db.CommandRun) contracts.TraceCommand {
	attempt := c.StepAttemptID
	return contracts.TraceCommand{
		ID: c.ID, StoryID: c.StoryID, ExecutionID: c.ExecutionID, RunID: c.RunID, StepAttemptID: c.StepAttemptID, WorkItemID: c.WorkItemID,
		LeaseAttempt: int(c.LeaseAttempt), StepID: c.StepID, TaskID: c.TaskID, OperationID: c.OperationID, Command: c.Command, Dir: c.Dir,
		TargetCommit: c.TargetCommit, ExitCode: i32int(c.ExitCode), Outcome: c.Outcome, Classification: c.Classification,
		Diagnostic: c.Diagnostic, StartedAt: c.StartedAt, EndedAt: c.EndedAt,
		Links: contracts.TraceLinks{Transcript: attemptTranscript(c.ExecutionID, &attempt, c.RunID), Run: "/api/v1/runs/" + c.RunID},
	}
}

// traceGroups adds up the calls and commands by the key each gives; an empty
// key is left out. The groups come sorted by key.
func traceGroups(calls []contracts.TraceCall, cmds []contracts.TraceCommand, callKey func(contracts.TraceCall) string, cmdKey func(contracts.TraceCommand) string) []contracts.TraceGroup {
	by := map[string]*contracts.TraceGroup{}
	get := func(k string) *contracts.TraceGroup {
		if by[k] == nil {
			by[k] = &contracts.TraceGroup{Key: k}
		}
		return by[k]
	}
	for _, c := range calls {
		if k := callKey(c); k != "" {
			addCall(&get(k).TraceTotals, c)
		}
	}
	for _, c := range cmds {
		if cmdKey == nil {
			break
		}
		if k := cmdKey(c); k != "" {
			addCommand(&get(k).TraceTotals, c)
		}
	}
	out := make([]contracts.TraceGroup, 0, len(by))
	for _, g := range by {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func addCall(t *contracts.TraceTotals, c contracts.TraceCall) {
	t.Calls++
	if c.CostUSD != nil {
		t.CostUSD += *c.CostUSD
	}
	if c.DurationMS != nil {
		t.DurationMS += *c.DurationMS
	}
	addTokens(&t.Tokens, c.Tokens)
}

func addCommand(t *contracts.TraceTotals, c contracts.TraceCommand) {
	t.Commands++
	if c.EndedAt != nil {
		t.DurationMS += c.EndedAt.Sub(c.StartedAt).Milliseconds()
	}
}

func (s *Service) buildTrace(ctx context.Context, q *db.Queries, storyID string, f contracts.TraceFilter, calls []db.LlmCall, cmds []db.CommandRun, events []db.TaskBudgetEvent) (contracts.StoryTraceView, error) {
	v := contracts.StoryTraceView{Calls: []contracts.TraceCall{}, Commands: []contracts.TraceCommand{}, Untracked: []contracts.TraceUntracked{}}
	ann, err := s.annotateCalls(ctx, q, storyID, calls)
	if err != nil {
		return v, err
	}
	for _, c := range calls {
		if !callMatches(c, f) {
			continue
		}
		tc := traceCall(c)
		if e := ann.byCall[c.ID]; e != nil {
			tc.Result, tc.RoundInput, tc.Pending, tc.ReadOnly = e.result, e.input, e.pending, e.readOnly
		}
		if !f.Pending || tc.Pending != nil {
			v.Calls = append(v.Calls, tc)
		}
	}
	for _, c := range cmds {
		if commandMatches(c, f) {
			v.Commands = append(v.Commands, traceCommand(c))
		}
	}
	for _, c := range v.Calls {
		addCall(&v.Totals, c)
	}
	for _, c := range v.Commands {
		addCommand(&v.Totals, c)
	}
	v.ByPhase = traceGroups(v.Calls, v.Commands, func(c contracts.TraceCall) string { return c.Phase },
		func(c contracts.TraceCommand) string {
			if c.OperationID != "" {
				return "integration"
			}
			return "implementation"
		})
	v.ByExecution = traceGroups(v.Calls, v.Commands, func(c contracts.TraceCall) string { return c.ExecutionID }, func(c contracts.TraceCommand) string { return c.ExecutionID })
	v.ByStep = traceGroups(v.Calls, v.Commands, func(c contracts.TraceCall) string { return c.StepID }, func(c contracts.TraceCommand) string { return c.StepID })
	v.ByRole = traceGroups(v.Calls, nil, func(c contracts.TraceCall) string { return c.Role }, nil)
	v.ByModel = traceGroups(v.Calls, nil, func(c contracts.TraceCall) string { return c.Model }, nil)
	v.Deviation = deviations(v.Calls, v.Commands, events, f)

	// An integration operation that made no call has a row of its own, so its
	// actions have somewhere to live. It is not a call: no total counts it.
	for _, op := range ann.operation {
		if f.ExecutionID == "" && (f.Phase == "" || f.Phase == op.Phase) && (f.Role == "" || f.Role == op.Role) && (!f.Pending || op.Pending != nil) {
			v.Calls = append(v.Calls, op)
		}
	}
	sort.SliceStable(v.Calls, func(i, j int) bool { return v.Calls[i].StartedAt.Before(v.Calls[j].StartedAt) })
	v.PendingSummary = summarizePending(v.Calls)

	// What ran before the traceability has no breakdown: only its total.
	if f.Phase == "" && f.Role == "" {
		runs, err := q.ListUntrackedRuns(ctx, db.ListUntrackedRunsParams{StoryID: storyID, ExecutionID: f.ExecutionID})
		if err != nil {
			return v, err
		}
		for _, r := range runs {
			v.Untracked = append(v.Untracked, contracts.TraceUntracked{RunID: r.ID, Kind: r.Kind, ExecutionID: r.ExecutionID, CostUSD: r.CostUsd, DurationMS: r.DurationMs, StartedAt: r.StartedAt, EndedAt: r.EndedAt})
		}
	}
	return v, nil
}

type devAcc struct {
	contracts.TraceDeviation
	attempts map[int64]bool
	slots    map[string]bool
	failed   map[[2]string]*contracts.TraceCommandFailure
}

func newDev(execution, step string) *devAcc {
	return &devAcc{TraceDeviation: contracts.TraceDeviation{ExecutionID: execution, StepID: step}, attempts: map[int64]bool{}, slots: map[string]bool{}, failed: map[[2]string]*contracts.TraceCommandFailure{}}
}

func (d *devAcc) attempt(id *int64, task, step, op string) {
	if id == nil || d.attempts[*id] {
		return
	}
	d.attempts[*id] = true
	d.slots[task+"\x00"+step+"\x00"+op] = true
}

func (d *devAcc) finish() contracts.TraceDeviation {
	d.Attempts = len(d.attempts)
	d.Retries = d.Attempts - len(d.slots)
	for _, f := range d.failed {
		d.FailedCommands = append(d.FailedCommands, *f)
	}
	sort.Slice(d.FailedCommands, func(i, j int) bool {
		a, b := d.FailedCommands[i], d.FailedCommands[j]
		if a.Classification != b.Classification {
			return a.Classification < b.Classification
		}
		return exitOf(a.ExitCode) < exitOf(b.ExitCode)
	})
	return d.TraceDeviation
}

func exitOf(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

// deviations tells, by task and by step, what departed from the straight
// path: retries, failures, the chains of corrections, the findings of the
// adversary, the commands that failed, the events of the budget, the cost
// against the median of the tasks and the gap between the tokens of the CLI
// and the estimate.
func deviations(calls []contracts.TraceCall, cmds []contracts.TraceCommand, events []db.TaskBudgetEvent, f contracts.TraceFilter) contracts.TraceDeviations {
	executions, steps := map[string]*devAcc{}, map[string]*devAcc{}
	acc := func(m map[string]*devAcc, k, execution, step string) *devAcc {
		if m[k] == nil {
			m[k] = newDev(execution, step)
		}
		return m[k]
	}
	// Chains of corrections: a call refers to the work item of the execution
	// whose feedback it received.
	stepOf, parents := map[string]string{}, map[string]string{}
	referenced := map[string]bool{}
	parentOf := func(c contracts.TraceCall) string {
		var refs struct {
			From string `json:"feedback_work_item_id"`
		}
		_ = json.Unmarshal(c.InputRefs, &refs)
		return refs.From
	}
	for _, c := range calls {
		stepOf[c.WorkItemID] = c.StepID
		if p := parentOf(c); p != "" {
			referenced[p], parents[c.WorkItemID] = true, p
		}
	}
	for _, c := range cmds {
		stepOf[c.WorkItemID] = c.StepID
	}
	chain := func(c contracts.TraceCall) []string {
		var out []string
		seen := map[string]bool{}
		for item := c.WorkItemID; item != "" && !seen[item]; item = parents[item] {
			seen[item] = true
			out = append(out, stepOf[item])
		}
		slices.Reverse(out)
		return out
	}
	for _, c := range calls {
		for _, d := range targets(c.ExecutionID, c.StepID, executions, steps, acc) {
			d.attempt(c.StepAttemptID, c.TaskID, c.StepID, c.OperationID)
			if c.Status != contracts.RunSucceeded {
				if d.Failures == nil {
					d.Failures = map[string]int{}
				}
				d.Failures[orDefault(c.ErrorKind, c.Status)]++
			}
			if c.Role == roleAdversary && c.FindingsCount != nil {
				d.AdversaryFindings += *c.FindingsCount
			}
			if c.CostUSD != nil {
				d.CostUSD += *c.CostUSD
			}
			if c.Tokens.EstInput+c.Tokens.EstOutput > 0 && c.CLIReported {
				d.TokenGap.Calls++
				d.TokenGap.CLITokens += c.Tokens.CLIInput + c.Tokens.CLIOutput
				d.TokenGap.EstTokens += c.Tokens.EstInput + c.Tokens.EstOutput
			}
			if !referenced[c.WorkItemID] && parentOf(c) != "" {
				d.FeedbackChains = append(d.FeedbackChains, chain(c))
			}
		}
	}
	for _, c := range cmds {
		for _, d := range targets(c.ExecutionID, c.StepID, executions, steps, acc) {
			sid := c.StepAttemptID
			d.attempt(&sid, c.TaskID, c.StepID, c.OperationID)
			if c.Outcome != contracts.OutcomeTestsPassed && (c.ExitCode == nil || *c.ExitCode != 0 || c.Outcome == contracts.OutcomeTestsFailed || c.Outcome == contracts.OutcomeExecutionError) {
				k := [2]string{c.Classification, fmt.Sprint(exitOf(c.ExitCode))}
				if d.failed[k] == nil {
					d.failed[k] = &contracts.TraceCommandFailure{Classification: c.Classification, ExitCode: c.ExitCode}
				}
				d.failed[k].Count++
			}
		}
	}
	// The events of the budget have no phase or role, only a task and, if the
	// event names it, a step.
	if f.Phase == "" && f.Role == "" {
		for _, e := range events {
			var ev contracts.TaskBudgetEvent
			_ = json.Unmarshal(e.Payload, &ev)
			if f.ExecutionID != "" && e.ExecutionID != f.ExecutionID {
				continue
			}
			for _, d := range targets(e.ExecutionID, ev.StepID, executions, steps, acc) {
				if d.BudgetEvents == nil {
					d.BudgetEvents = map[string]int{}
				}
				d.BudgetEvents[e.Kind]++
			}
		}
	}
	out := contracts.TraceDeviations{ByExecution: []contracts.TraceDeviation{}, ByStep: []contracts.TraceDeviation{}}
	for _, d := range executions {
		out.ByExecution = append(out.ByExecution, d.finish())
	}
	for _, d := range steps {
		out.ByStep = append(out.ByStep, d.finish())
	}
	sort.Slice(out.ByExecution, func(i, j int) bool { return out.ByExecution[i].ExecutionID < out.ByExecution[j].ExecutionID })
	sort.Slice(out.ByStep, func(i, j int) bool { return out.ByStep[i].StepID < out.ByStep[j].StepID })
	if len(out.ByExecution) >= 3 {
		costs := make([]float64, len(out.ByExecution))
		for i, d := range out.ByExecution {
			costs[i] = d.CostUSD
		}
		sort.Float64s(costs)
		med := costs[len(costs)/2]
		if len(costs)%2 == 0 {
			med = (costs[len(costs)/2-1] + costs[len(costs)/2]) / 2
		}
		for i := range out.ByExecution {
			m := med
			out.ByExecution[i].MedianCostUSD = &m
			if med > 0 {
				r := out.ByExecution[i].CostUSD / med
				out.ByExecution[i].CostRatio = &r
			}
		}
	}
	for i := range out.ByExecution {
		out.ByExecution[i].TokenGap.Diff = out.ByExecution[i].TokenGap.EstTokens - out.ByExecution[i].TokenGap.CLITokens
	}
	for i := range out.ByStep {
		out.ByStep[i].TokenGap.Diff = out.ByStep[i].TokenGap.EstTokens - out.ByStep[i].TokenGap.CLITokens
	}
	return out
}

// targets are the accumulators an item feeds: its task and its step. The
// runs of plan, review and elaboration have neither.
func targets(execution, step string, executions, steps map[string]*devAcc, acc func(map[string]*devAcc, string, string, string) *devAcc) []*devAcc {
	var out []*devAcc
	if execution != "" {
		out = append(out, acc(executions, execution, execution, ""))
	}
	if step != "" {
		out = append(out, acc(steps, step, "", step))
	}
	return out
}
