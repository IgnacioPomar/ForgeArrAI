package circuit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dor/internal/work"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// The report of a Task split into Subtasks is written by the Task reporter
// (contracts.RoleTaskReporter) once the Task is merged into the story, from
// the summary and the report of each of its Subtasks. It runs read only, with
// the cheap model and the cost cap fixed in the execution, and blocks
// nothing: the Task is done when it is merged and the execution goes on
// meanwhile. If the reporter fails the Task keeps a provisional report that
// joins those of its Subtasks (TaskReportFailed) and a person can retry. A
// Task without Subtasks has no report of its own and never makes the call.

// stepTaskReport is the id of the work items of the reporter.
const stepTaskReport = "task_report"

// DefaultTaskReportBudgetUSD is the cost cap of a call of the reporter.
const DefaultTaskReportBudgetUSD = 0.30

const defaultTaskReportTimeoutSeconds = 600

var taskReportSchema = work.Schema{Required: []string{"outcome", "report_md"}, Properties: map[string]string{"outcome": "string", "report_md": "string",
	"model": "string", "session_id": "string", "invocation": "object", "metrics": "object", "logs_ref": "string"}}

// SetTaskReporter sets the Task reporter of the executions that were created
// without one (contracts.CreateExecutionRequest.TaskReporter).
func (c *Circuit) SetTaskReporter(r contracts.AgentRole) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reporter = &r
}

// reporterFor is the Task reporter of t: the one fixed in the execution, else
// the default of the circuit (with the built-in prompt of the runner).
func (c *Circuit) reporterFor(t *execution) contracts.AgentRole {
	switch {
	case t.req.TaskReporter != nil:
		return *t.req.TaskReporter
	case c.reporter != nil:
		return *c.reporter
	}
	return contracts.AgentRole{Role: contracts.RoleTaskReporter}
}

// subtaskReports are the summary and the report of each Subtask of the Task,
// in order.
func subtaskReports(t *execution, taskID string) []contracts.TaskReportSubtask {
	var out []contracts.TaskReportSubtask
	for _, u := range t.view.Tasks {
		if u.ParentTaskID != taskID {
			continue
		}
		var h struct {
			Summary  string `json:"summary"`
			ReportMD string `json:"report_md"`
		}
		_ = json.Unmarshal(u.Handoff, &h)
		out = append(out, contracts.TaskReportSubtask{ID: u.ID, Title: u.Title, Commit: u.Commit,
			Summary: strings.TrimSpace(h.Summary), ReportMD: strings.TrimSpace(h.ReportMD)})
	}
	return out
}

// provisionalReport joins the reports of the Subtasks (their summary when
// they wrote none): what a Task has while its report is not written.
func provisionalReport(title string, subs []contracts.TaskReportSubtask) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n_Provisional report: the reports of its Subtasks, joined._\n", title)
	for _, s := range subs {
		body := s.ReportMD
		if body == "" {
			body = s.Summary
		}
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", s.Title, body)
	}
	return b.String()
}

// startReport queues the report of the Task pt, just merged. The Task is
// done either way; a report that cannot be queued is a failed one.
func (c *Circuit) startReport(ctx context.Context, t *execution, pt *contracts.ExecutionParentTask) {
	subs := subtaskReports(t, pt.ID)
	if len(subs) == 0 {
		return
	}
	pt.ReportMD, pt.ReportReason = provisionalReport(parentTitle(pt), subs), ""
	role := c.reporterFor(t)
	budget := role.MaxBudgetUSD
	if budget <= 0 {
		budget = DefaultTaskReportBudgetUSD
	}
	spec := contracts.TaskReportSpec{StoryID: t.req.StoryID, TaskID: branchID(pt), Title: parentTitle(pt), StoryTitle: t.req.StorySummary,
		MergeCommit: pt.MergeCommit, Subtasks: subs, Role: role.Role, Model: role.Model, SessionID: newUUID(), MaxBudgetUSD: budget,
		TimeoutSeconds: defaultTaskReportTimeoutSeconds}
	if p := role.Prompt; p != nil {
		spec.Prompt, _ = workflowdef.RenderTemplate(p.Content, map[string]string{"task_title": spec.Title, "task_goal": spec.Goal, "story_title": spec.StoryTitle})
		spec.PromptRef, spec.PromptSha256 = p.Ref, p.Sha256
	}
	if err := c.enqueue(ctx, t, stepTaskReport, contracts.KindTaskReport, pt.MergeCommit, "", taskReportSchema,
		contracts.RunnerAction{TaskReport: &spec}, attempt{promptRef: spec.PromptRef, promptSha256: spec.PromptSha256}); err != nil {
		pt.ReportStatus, pt.ReportReason = contracts.TaskReportFailed, "the report could not be queued: "+err.Error()
		return
	}
	ex := t.attempts[len(t.attempts)-1]
	ex.task = pt.ID
	pt.ReportStatus = contracts.TaskReportRunning
}

// reportOf is the Task whose report the work item ex asks for.
func (t *execution) reportOf(ex *attempt) *contracts.ExecutionParentTask {
	if ex.kind != contracts.KindTaskReport {
		return nil
	}
	return t.view.ParentTask(ex.task)
}

// awaitsReport tells whether the Task pt still waits for the result of ex: its
// report runs and ex is the latest call made for it. All the reports share
// stepTaskReport and several Tasks can have one in flight, so the latest call
// of the step is not enough.
func (t *execution) awaitsReport(pt *contracts.ExecutionParentTask, ex *attempt) bool {
	if pt == nil || pt.ReportStatus != contracts.TaskReportRunning {
		return false
	}
	for i := len(t.attempts) - 1; i >= 0; i-- {
		if a := t.attempts[i]; a.kind == contracts.KindTaskReport && a.task == ex.task {
			return a == ex
		}
	}
	return false
}

// reportDone applies the result of the reporter: the report of the Task, or a
// failed report when it comes empty.
func (c *Circuit) reportDone(t *execution, ex *attempt, out contracts.TaskReportOutput) {
	ex.outcome = out.Outcome
	pt := t.reportOf(ex)
	if !t.awaitsReport(pt, ex) {
		ex.message = "the Task no longer awaits this report: result ignored"
		return
	}
	if strings.TrimSpace(out.ReportMD) == "" {
		pt.ReportStatus, pt.ReportReason = contracts.TaskReportFailed, "the reporter answered an empty report"
		return
	}
	pt.ReportStatus, pt.ReportMD, pt.ReportReason = contracts.TaskReportDone, strings.TrimSpace(out.ReportMD), ""
}

// reportFailed marks the report of the Task of ex as failed once its work
// item ran out of attempts. The provisional report stays.
func (c *Circuit) reportFailed(t *execution, ex *attempt, kind, message string) {
	pt := t.reportOf(ex)
	if !t.awaitsReport(pt, ex) {
		return
	}
	pt.ReportStatus, pt.ReportReason = contracts.TaskReportFailed, strings.TrimSpace(kind+": "+message)
	if ex.errorKind == "" {
		ex.errorKind = kind
	}
	if ex.message == "" {
		ex.message = message
	}
}

// RetryTaskReport queues the report of the Task taskID of execution id again
// when it failed. Asked while it runs, or once it is done, it changes
// nothing.
func (c *Circuit) RetryTaskReport(ctx context.Context, id, taskID string) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.executions[id]
	if t == nil {
		return contracts.ExecutionView{}, ErrNotFound
	}
	pt := t.view.ParentTask(taskID)
	if pt == nil {
		return contracts.ExecutionView{}, fmt.Errorf("%w: the execution has no Task %q with Subtasks", ErrNotFound, taskID)
	}
	if pt.ReportStatus != contracts.TaskReportFailed {
		if pt.ReportStatus == "" {
			return contracts.ExecutionView{}, fmt.Errorf("%w: the Task %s has no report to retry", ErrConflict, taskID)
		}
		return c.viewLocked(ctx, t), nil
	}
	t.view.UpdatedAt = c.clock()
	c.startReport(ctx, t, pt)
	if pt.ReportStatus == contracts.TaskReportFailed {
		return contracts.ExecutionView{}, fmt.Errorf("%w: %s", ErrConflict, pt.ReportReason)
	}
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// reconcileReports closes, before a view is built, the reports whose work
// item failed without a result (its lease expired with no attempts left). The
// report becomes TaskReportFailed with the reason, keeps its provisional text
// and can be retried; the execution is never blocked by it.
func (c *Circuit) reconcileReports(ctx context.Context, t *execution) {
	changed := false
	for _, ex := range t.attempts {
		if ex.kind != contracts.KindTaskReport || ex.errorKind != "" {
			continue
		}
		if item, err := c.queue.Get(ctx, ex.itemID); err == nil && item.Status == work.ItemFailed {
			c.reportFailed(t, ex, "lease_expired", "the reporter ran out of attempts without a result")
			changed = true
		}
	}
	if changed {
		_ = c.save(ctx, t)
	}
}

// cancelReports cancels the reports of an execution that is superseded,
// taken by a runner or not, so that they do not run after it, and fails them
// with the reason. The caller saves.
func (c *Circuit) cancelReports(ctx context.Context, t *execution) {
	for _, ex := range t.attempts {
		if ex.kind != contracts.KindTaskReport {
			continue
		}
		// A leased item is asked to stop; its late result, if any, is neither
		// applied nor stored as a report, because it is no longer awaited (its
		// call is still recorded).
		_, _ = c.queue.Cancel(ctx, ex.itemID)
		c.reportFailed(t, ex, "cancelled", "the execution was superseded before a runner wrote the report")
	}
}
