package circuit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// minBalanceUSD is the smallest balance worth an invocation: the minimum cap
// of contracts.EnforcementFor. Below it the cost budget of a unit is spent.
const minBalanceUSD = 0.01

// Error kinds of an agent invocation the runner stopped at a limit of the
// budget of its unit.
const (
	errorBudgetExhausted = "budget_exhausted"
	errorTimeLimit       = "time_limit"
)

// taskBudget is what the agent invocations of a unit spent against its
// budget. sel is nil for a unit outside the policy (no snapshot or legacy),
// which only records its consumption, unless the legacy snapshot enforces a
// limit (a correction when there is no policy). Limits include the extensions
// granted by people; zero is no limit.
type taskBudget struct {
	sel          *contracts.SelectionSnapshot
	spentUSD     float64
	elapsed      time.Duration
	limitUSD     float64
	limitMinutes int
	extraUSD     float64
	extraMinutes int
	violations   int
}

// budgetOf is the budget of unit i.
func (t *execution) budgetOf(i int) taskBudget {
	var b taskBudget
	if i < 0 || i >= len(t.view.Tasks) {
		return b
	}
	id := t.view.Tasks[i].ID
	b.spentUSD, b.elapsed = t.taskSpent(id)
	for _, e := range t.view.BudgetEvents {
		if e.Task == id && e.Kind == contracts.BudgetExtended {
			b.extraUSD += e.ExtraUSD
			b.extraMinutes += e.ExtraMinutes
		}
		if e.Task == id && e.Kind == contracts.BudgetViolation {
			b.violations++
		}
	}
	if i >= len(t.req.Tasks) || t.req.Tasks[i].Selection == nil {
		return b
	}
	if sel := t.req.Tasks[i].Selection; sel.Legacy && !sel.BoundLegacy() {
		return b
	}
	b.sel = t.req.Tasks[i].Selection
	if b.sel.Budget.MaxCostUSD > 0 {
		b.limitUSD = b.sel.Budget.MaxCostUSD + b.extraUSD
	}
	if b.sel.Budget.MaxMinutes > 0 {
		b.limitMinutes = b.sel.Budget.MaxMinutes + b.extraMinutes
	}
	return b
}

// enforced reports whether the circuit cuts the unit when its budget runs
// out: a selection of the policy with budget.enforce, or a legacy one that
// asks for it with a limit (a correction when there is no policy). Any other
// legacy unit is never cut.
func (b taskBudget) enforced() bool { return b.sel != nil && b.sel.BudgetEnforce }

func (b taskBudget) remainingUSD() float64 { return b.limitUSD - b.spentUSD }

func (b taskBudget) remaining() time.Duration {
	return time.Duration(b.limitMinutes)*time.Minute - b.elapsed
}

// exhausted is the limit of the budget that ran out (cost first), "" while
// both have a balance.
func (b taskBudget) exhausted() string {
	switch {
	case b.limitUSD > 0 && b.remainingUSD() < minBalanceUSD:
		return contracts.BudgetCost
	case b.limitMinutes > 0 && b.remaining() < time.Second:
		return contracts.BudgetTime
	}
	return ""
}

func (b taskBudget) thresholds() []float64 {
	if b.sel != nil && len(b.sel.Thresholds) > 0 {
		return b.sel.Thresholds
	}
	return contracts.DefaultBudgetThresholds
}

// fraction is the part of the limit of dim the unit spent; 0 without limit.
func (b taskBudget) fraction(dim string) float64 {
	switch {
	case dim == contracts.BudgetCost && b.limitUSD > 0:
		return b.spentUSD / b.limitUSD
	case dim == contracts.BudgetTime && b.limitMinutes > 0:
		return b.elapsed.Minutes() / float64(b.limitMinutes)
	}
	return 0
}

// event is a budget event of the unit with what it spent and its limits.
func (b taskBudget) event(task, kind string) contracts.TaskBudgetEvent {
	return contracts.TaskBudgetEvent{Task: task, Kind: kind, SpentUSD: b.spentUSD, LimitUSD: b.limitUSD,
		ElapsedMS: b.elapsed.Milliseconds(), LimitMinutes: b.limitMinutes}
}

// view is the budget of the unit as the task view shows it.
func (b taskBudget) view() *contracts.TaskBudgetView {
	v := &contracts.TaskBudgetView{SpentUSD: b.spentUSD, ElapsedMS: b.elapsed.Milliseconds(), LimitUSD: b.limitUSD, LimitMinutes: b.limitMinutes,
		ExtraUSD: b.extraUSD, ExtraMinutes: b.extraMinutes, Enforced: b.enforced(), Violations: b.violations}
	if b.sel != nil {
		v.Thresholds = slices.Clone(b.thresholds())
		v.Exhausted = b.exhausted() != ""
	}
	return v
}

// governedBudget is the budget of unit i when step runs under its selection:
// not for a step whose model the flow fixes (see taskEnforcement) nor for a
// unit outside the policy.
func (t *execution) governedBudget(step workflowdef.Step, i int) (taskBudget, bool) {
	if i < 0 || i >= len(t.req.Tasks) {
		return taskBudget{}, false
	}
	if _, fixed := step.FixedModel(t.req.Tasks[i].Complexity); fixed {
		return taskBudget{}, false
	}
	b := t.budgetOf(i)
	return b, b.sel != nil
}

func (t *execution) taskIndexOf(id string) (int, bool) {
	if id == "" {
		return 0, false
	}
	i := slices.IndexFunc(t.view.Tasks, func(u contracts.ExecutionTaskView) bool { return u.ID == id })
	return i, i >= 0
}

// addBudgetEvent appends e to the budget events of the task.
func (t *execution) addBudgetEvent(e contracts.TaskBudgetEvent, at time.Time) {
	e.Seq, e.At = len(t.view.BudgetEvents)+1, at
	t.view.BudgetEvents = append(t.view.BudgetEvents, e)
}

// budgetSpent accounts for the invocation ex of an agent step of a unit once
// its metrics arrived (its delivery, or the metrics of its failure): it emits
// the thresholds of the budget the unit reached since the last extension and
// the models it used that the selection does not allow. A unit outside the
// policy only records its consumption, which its view shows.
func (t *execution) budgetSpent(step workflowdef.Step, ex *attempt, at time.Time) {
	i, ok := t.taskIndexOf(ex.task)
	if !ok {
		return
	}
	b, governed := t.governedBudget(step, i)
	if !governed {
		return
	}
	id := t.view.Tasks[i].ID
	since := 0
	for k, e := range t.view.BudgetEvents {
		if e.Task == id && e.Kind == contracts.BudgetExtended {
			since = k + 1
		}
	}
	reached := func(dim string, th float64) bool {
		return slices.ContainsFunc(t.view.BudgetEvents[since:], func(e contracts.TaskBudgetEvent) bool {
			return e.Task == id && e.Kind == contracts.BudgetThreshold && e.Dimension == dim && e.Threshold == th
		})
	}
	for _, dim := range []string{contracts.BudgetCost, contracts.BudgetTime} {
		f := b.fraction(dim)
		for _, th := range b.thresholds() {
			if f < th || reached(dim, th) {
				continue
			}
			e := b.event(id, contracts.BudgetThreshold)
			e.Dimension, e.Threshold, e.StepID, e.WorkItemID = dim, th, ex.stepID, ex.itemID
			e.Reason = fmt.Sprintf("the unit spent %.0f%% of its %s budget", f*100, dim)
			t.addBudgetEvent(e, at)
		}
	}
	if v := t.selectionViolation(i, b.sel, ex.output); v != nil {
		e := b.event(id, contracts.BudgetViolation)
		e.StepID, e.WorkItemID, e.Models, e.Allowed, e.Reason = ex.stepID, ex.itemID, v.models, v.allowed, v.reason
		t.addBudgetEvent(e, at)
		t.view.Events = append(t.view.Events, contracts.ExecutionEvent{At: at, Kind: contracts.EventSelectionViolation, Task: id, StepID: ex.stepID, Reason: v.reason})
		detail := v.reason + ". " + v.allowedText() + ". Detected after the run from the usage the CLI reported; nothing prevented it."
		t.view.Findings = append(t.view.Findings, contracts.ExecutionFinding{
			Finding: contracts.Finding{Severity: "should", Title: fmt.Sprintf("%s broke the selection of unit %s", ex.stepID, id), Detail: detail},
			Source:  contracts.FindingSelectionPolicy, Task: id, StepID: ex.stepID, WorkItemID: ex.itemID, At: at,
		})
	}
}

// violation is how an invocation broke the delegation rules of its
// selection: the models it used that the selection does not allow, and the
// ones it allows.
type violation struct {
	models, allowed []string
	reason          string
	// streamed: the models are those of the subagents in the stream, not
	// the fallback of models_used.
	streamed bool
}

// selectionViolation checks the models the subagents of an invocation of unit
// i answered with (subagent_models, read from the stream) against the subagent
// models of the selection (see allowedSubagentModels). The model of the unit
// is not exempt: a subagent that inherits it when the policy lists other
// models is a violation. Only a run that delegated (it called the tools that
// launch subagents) is checked, and the auxiliary models the CLI uses on its
// own (titles, summaries) are not subagent models. models_used, which has
// them and the model of the main agent, is only the fallback of a run that
// delegated but streamed no subagent event: then the model of the unit is
// also allowed, as the main agent's. A delegation the selection bans is a
// violation by itself. The CLI cannot restrict the models beforehand; this
// only detects them.
func (t *execution) selectionViolation(i int, sel *contracts.SelectionSnapshot, output json.RawMessage) *violation {
	var out struct {
		ModelsUsed     []string `json:"models_used"`
		Delegations    int      `json:"delegations"`
		SubagentModels []string `json:"subagent_models"`
	}
	if sel.Legacy || json.Unmarshal(output, &out) != nil || out.Delegations == 0 {
		return nil // a legacy unit has no delegation rules to break
	}
	m, _ := t.taskChoice(i)
	if m == "" {
		m = t.req.Model
	}
	v := &violation{allowed: allowedSubagentModels(sel.Delegation, m), streamed: len(out.SubagentModels) > 0}
	used, allowed := out.SubagentModels, v.allowed
	if !v.streamed {
		used = out.ModelsUsed
		if !slices.Contains(allowed, m) {
			allowed = append([]string{m}, allowed...)
		}
	}
	for _, um := range used {
		if !slices.ContainsFunc(allowed, func(a string) bool { return sameModel(um, a) }) {
			v.models = append(v.models, um)
		}
	}
	v.allowed = allowed
	switch {
	case !sel.Delegation.AllowSubagents:
		v.reason = fmt.Sprintf("the run launched subagents %d time(s) although the selection does not allow them", out.Delegations)
		if len(v.models) > 0 {
			v.reason += ", with " + strings.Join(v.models, ", ")
		}
	case len(v.models) > 0:
		v.reason = "the run used subagent models the selection does not allow: " + strings.Join(v.models, ", ")
	default:
		return nil
	}
	return v
}

// allowedSubagentModels are the models the subagents of a unit on model may
// use: none without allow_subagents; allowed_subagent_models with it, and,
// when that list is empty, only the model of the unit, which a subagent
// inherits by default.
func allowedSubagentModels(d contracts.PolicyDelegation, model string) []string {
	switch {
	case !d.AllowSubagents:
		return nil
	case len(d.AllowedSubagentModels) == 0:
		return []string{model}
	}
	return slices.Clone(d.AllowedSubagentModels)
}

// allowedText says what a violation compared with, for the finding.
func (v *violation) allowedText() string {
	if !v.streamed {
		return "Allowed models (main agent and subagents): " + strings.Join(v.allowed, ", ")
	}
	if len(v.allowed) == 0 {
		return "Allowed subagent models: none"
	}
	return "Allowed subagent models: " + strings.Join(v.allowed, ", ")
}

// sameModel matches a model reported by the CLI with a model id of the
// policy: the same id, or the id with a date (claude-sonnet-5-5-20261001) or
// a context qualifier (claude-sonnet-5-5[1m]). Another id that merely starts
// with it (claude-haiku-5 and claude-haiku-5-5) is not the same model.
func sameModel(used, id string) bool {
	rest, ok := strings.CutPrefix(used, id)
	if id == "" || !ok {
		return false
	}
	if rest == "" || strings.HasPrefix(rest, "[") {
		return true
	}
	date, ok := strings.CutPrefix(rest, "-")
	return ok && len(date) == 8 && strings.Trim(date, "0123456789") == ""
}

// holdForBudget pauses the task instead of launching an agent step of the
// current unit whose budget ran out (budget.enforce, not legacy, a step under
// the selection): no invocation is launched without balance. fb is the
// invocation held back, sent when a person extends the budget.
func (t *execution) holdForBudget(step workflowdef.Step, fb *feedback) bool {
	if t.task() == nil {
		return false
	}
	b, governed := t.governedBudget(step, t.view.CurrentTask)
	if !governed || !b.enforced() {
		return false
	}
	dim := b.exhausted()
	if dim == "" {
		return false
	}
	var resume *contracts.BudgetResume
	if fb != nil {
		resume = &contracts.BudgetResume{From: fb.from, Max: fb.max, TestedCommit: fb.testedCommit, Diagnostics: fb.diagnostics, Findings: fb.findings, Reply: fb.reply()}
	}
	why := fmt.Sprintf("the %s budget of the unit ran out before %s could run", dim, step.ID)
	t.budgetPause(step, b, dim, why, "", &contracts.BudgetPause{Resume: resume}, "")
	return true
}

// budgetPause pauses the task because the budget of the current unit ran
// out in dim, until a person extends it (or stops the task). why opens the
// message; commit is where the worktree was left; bp carries what the
// extension resumes (Resume or Failure).
func (t *execution) budgetPause(step workflowdef.Step, b taskBudget, dim, why, commit string, bp *contracts.BudgetPause, item string) {
	u := t.task()
	spent := fmt.Sprintf("$%.2f of $%.2f", b.spentUSD, b.limitUSD)
	if dim == contracts.BudgetTime {
		spent = fmt.Sprintf("%.0f of %d minutes", b.elapsed.Minutes(), b.limitMinutes)
	}
	bp.Dimension, bp.SpentUSD, bp.LimitUSD, bp.ElapsedMS, bp.LimitMinutes = dim, b.spentUSD, b.limitUSD, b.elapsed.Milliseconds(), b.limitMinutes
	t.pause(contracts.ExecutionPause{
		Reason: contracts.PauseLimit, StepID: step.ID, Commit: commit, Budget: bp,
		Message: fmt.Sprintf("%s (%s spent, an estimate of the provider); extend the %s budget to resume", why, spent, dim),
	})
	e := b.event(u.ID, contracts.BudgetPaused)
	e.Dimension, e.StepID, e.WorkItemID, e.Reason = dim, step.ID, item, t.view.Pause.Message
	t.addBudgetEvent(e, t.view.UpdatedAt)
}

// stoppedByBudget pauses the task on an agent invocation of the current unit
// that failed and left its budget spent, instead of failing it: no invocation
// is launched without balance. When the runner stopped the run at its cost
// cap or time limit (budget_exhausted, time_limit), the extension resumes its
// session on the WIP commit the runner left. Any other failure keeps its
// error kind and message in the pause, and the extension recovers the failed
// run as ResumeFailure does. False when the unit keeps a balance after a
// failure that is not a budget stop, and for a unit that is not cut.
func (t *execution) stoppedByBudget(ex *attempt, errorKind, message string, metrics json.RawMessage) bool {
	u := t.task()
	if ex.kind != "agent" || u == nil || ex.task != u.ID || t.flow == nil {
		return false
	}
	step, ok := t.flow.step(ex.stepID)
	if !ok {
		return false
	}
	b, governed := t.governedBudget(step, t.view.CurrentTask)
	if !governed || !b.enforced() {
		return false
	}
	var dim string
	switch errorKind {
	case errorBudgetExhausted:
		dim = contracts.BudgetCost
	case errorTimeLimit:
		dim = contracts.BudgetTime
	default:
		if dim = b.exhausted(); dim == "" {
			return false
		}
	}
	var m contracts.FailureMetrics
	_ = json.Unmarshal(metrics, &m)
	if u.BaseCommit == "" {
		u.BaseCommit = m.TaskBase
	}
	if errorKind != errorBudgetExhausted && errorKind != errorTimeLimit {
		// The run failed for another reason: say so, and recover it.
		t.flowStep(step.ID).Status = string(workflowdef.StepFailed)
		why := fmt.Sprintf("%s failed (%s: %s) and left the %s budget of the unit spent", step.ID, errorKind, oneLine(message, 300), dim)
		t.budgetPause(step, b, dim, why, t.head(), &contracts.BudgetPause{
			Failure: &contracts.BudgetFailure{WorkItemID: ex.itemID, ErrorKind: errorKind, Message: message},
		}, ex.itemID)
		return true
	}
	commit := m.WIPCommit
	if commit == "" {
		commit = t.head()
	}
	reply := fmt.Sprintf("The platform stopped you because the %s budget of the unit ran out (%s). A person extended it: go on with the unit from where you were.", dim, errorKind)
	if m.WIPCommit != "" {
		reply += " The worktree is at " + m.WIPCommit + ": what you had not committed was committed there as work in progress."
	}
	t.flowStep(step.ID).Status = string(workflowdef.StepRunning)
	why := fmt.Sprintf("the runner stopped %s at the %s limit of the unit (%s)", step.ID, dim, errorKind)
	t.budgetPause(step, b, dim, why, commit, &contracts.BudgetPause{
		Resume: &contracts.BudgetResume{From: feedbackFromHuman, TestedCommit: commit, Reply: reply},
	}, ex.itemID)
	return true
}

// oneLine is s on one line, cut at n runes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// checkBudgetResponse validates the extension of a response: only a retry of
// a pause for budget takes one, it must extend the limit that ran out and
// leave a balance in every limit.
func (t *execution) checkBudgetResponse(p contracts.ExecutionPause, resp contracts.ExecutionHumanResponse) error {
	ext := resp.Budget
	if p.Budget == nil || resp.Decision != contracts.DecisionRetry {
		if ext != nil {
			return fmt.Errorf("%w: a budget extension only resumes a pause for budget", ErrInvalid)
		}
		return nil
	}
	if ext == nil {
		return fmt.Errorf("%w: the %s budget of the unit ran out: a retry needs an extension (budget.extra_usd, budget.extra_minutes)", ErrInvalid, p.Budget.Dimension)
	}
	if !(ext.ExtraUSD >= 0) || ext.ExtraMinutes < 0 {
		return fmt.Errorf("%w: an extension adds a positive amount to the budget", ErrInvalid)
	}
	switch {
	case p.Budget.Dimension == contracts.BudgetCost && ext.ExtraUSD == 0:
		return fmt.Errorf("%w: the cost budget of the unit ran out: the extension must add to it (budget.extra_usd)", ErrInvalid)
	case p.Budget.Dimension == contracts.BudgetTime && ext.ExtraMinutes == 0:
		return fmt.Errorf("%w: the time budget of the unit ran out: the extension must add to it (budget.extra_minutes)", ErrInvalid)
	}
	i, ok := t.taskIndexOf(p.Task)
	if !ok {
		return fmt.Errorf("%w: the unit %q of the pause is not in the task", ErrConflict, p.Task)
	}
	b := t.budgetOf(i)
	if b.limitUSD > 0 {
		b.limitUSD += ext.ExtraUSD
	}
	if b.limitMinutes > 0 {
		b.limitMinutes += ext.ExtraMinutes
	}
	if dim := b.exhausted(); dim != "" {
		return fmt.Errorf("%w: the extension leaves no balance in the %s budget of the unit (spent $%.2f of $%.2f, %.0f of %d minutes)",
			ErrInvalid, dim, b.spentUSD, b.limitUSD, b.elapsed.Minutes(), b.limitMinutes)
	}
	return nil
}

// budgetRecovery is the failed run behind a pause for budget whose extension
// recovers it, checked as ResumeFailure checks it.
func (c *Circuit) budgetRecovery(ctx context.Context, t *execution, p contracts.ExecutionPause) (*attempt, recovery, error) {
	f := p.Budget.Failure
	i := slices.IndexFunc(t.attempts, func(ex *attempt) bool { return ex.itemID == f.WorkItemID })
	if i < 0 || i != len(t.attempts)-1 {
		return nil, recovery{}, fmt.Errorf("%w: the failed run %s is no longer the latest execution of the task", ErrConflict, f.WorkItemID)
	}
	rec, err := c.recoverable(ctx, t, t.attempts[i])
	return t.attempts[i], rec, err
}

// extendBudget records the extension of a person on the unit of the pause.
func (t *execution) extendBudget(p contracts.ExecutionPause, resp contracts.ExecutionHumanResponse, at time.Time) {
	i, _ := t.taskIndexOf(p.Task)
	b := t.budgetOf(i)
	e := b.event(p.Task, contracts.BudgetExtended)
	e.Dimension, e.StepID, e.ExtraUSD, e.ExtraMinutes = p.Budget.Dimension, p.StepID, resp.Budget.ExtraUSD, resp.Budget.ExtraMinutes
	e.Author, e.Reason = resp.Budget.Author, resp.Note
	if b.limitUSD > 0 {
		e.LimitUSD += e.ExtraUSD
	}
	if b.limitMinutes > 0 {
		e.LimitMinutes += e.ExtraMinutes
	}
	t.addBudgetEvent(e, at)
}

// resumeBudget runs again what the budget held back, once extended: the
// invocation that was not launched, the session of the agent the runner
// stopped (on the commit it left), or the recovery of a run that failed for
// another reason.
func (c *Circuit) resumeBudget(ctx context.Context, t *execution, step workflowdef.Step, p contracts.ExecutionPause, resp contracts.ExecutionHumanResponse) error {
	if p.Budget.Failure != nil {
		ex, rec, err := c.budgetRecovery(ctx, t, p)
		if err != nil {
			return err
		}
		t.extendBudget(p, resp, t.view.UpdatedAt)
		return c.enqueueRecovery(ctx, t, ex, rec)
	}
	t.extendBudget(p, resp, t.view.UpdatedAt)
	st := t.flowStep(step.ID)
	st.Status = string(workflowdef.StepRunning)
	status, taskStatus := contracts.ExecutionImplementing, contracts.TaskImplementing
	var fb *feedback
	if r := p.Budget.Resume; r != nil {
		fb = &feedback{from: r.From, max: r.Max, testedCommit: r.TestedCommit, diagnostics: r.Diagnostics, findings: r.Findings, answers: r.Reply}
		if r.From != feedbackFromHuman {
			status, taskStatus = contracts.ExecutionCorrecting, contracts.TaskCorrecting
		}
	}
	t.view.Status = status
	if u := t.task(); u != nil {
		u.Status = taskStatus
	}
	return c.enqueueAgent(ctx, t, step, fb)
}
