package circuit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/work"
	"dor/pkg/contracts"
)

// Superseding an execution cancels the reports no runner took and fails them
// with the reason 'cancelled'; the Task stays as it was.
func TestSupersedeCancelsTheUnclaimedTaskReport(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	c := New(q, time.Now)
	require.NoError(t, q.Enqueue(ctx, work.WorkItem{ID: "R-1", Kind: contracts.KindTaskReport, MaxAttempts: 2}))
	tk := &execution{view: contracts.ExecutionView{ID: "T-1", Status: contracts.ExecutionAwaitingPlan,
		ParentTasks: []contracts.ExecutionParentTask{{ID: "api", Status: contracts.ParentTaskMerged, ReportStatus: contracts.TaskReportRunning}}}}
	tk.attempts = []*attempt{{itemID: "R-1", stepID: stepTaskReport, kind: contracts.KindTaskReport, task: "api"}}
	c.executions["T-1"] = tk

	view, err := c.Supersede(ctx, "T-1", "T-2")
	require.NoError(t, err)
	pt := view.ParentTasks[0]
	assert.Equal(t, contracts.TaskReportFailed, pt.ReportStatus)
	assert.Contains(t, pt.ReportReason, "cancelled")
	item, err := q.Get(ctx, "R-1")
	require.NoError(t, err)
	assert.Equal(t, work.ItemFailed, item.Status)
	assert.True(t, item.CancelRequested)
	assert.Equal(t, "cancelled", view.Attempts[0].ErrorKind)
}

// A report a runner already took is failed at once when the execution is
// superseded: the item is asked to stop and its late result is ignored.
func TestSupersedeFailsATaskReportAlreadyLeased(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	c := New(q, time.Now)
	require.NoError(t, q.Enqueue(ctx, work.WorkItem{ID: "R-1", Kind: contracts.KindTaskReport, MaxAttempts: 2}))
	lease, err := q.ClaimFor(ctx, "r1", nil)
	require.NoError(t, err)
	tk := &execution{view: contracts.ExecutionView{ID: "T-1", Status: contracts.ExecutionAwaitingPlan,
		ParentTasks: []contracts.ExecutionParentTask{{ID: "api", Status: contracts.ParentTaskMerged, ReportStatus: contracts.TaskReportRunning}}}}
	tk.attempts = []*attempt{{itemID: "R-1", stepID: stepTaskReport, kind: contracts.KindTaskReport, task: "api"}}
	c.executions["T-1"] = tk
	c.byItem["R-1"] = "T-1"

	view, err := c.Supersede(ctx, "T-1", "T-2")
	require.NoError(t, err)
	assert.Equal(t, contracts.TaskReportFailed, view.ParentTasks[0].ReportStatus)
	item, err := q.Get(ctx, "R-1")
	require.NoError(t, err)
	assert.True(t, item.CancelRequested)

	// The runner answers anyway: the report is no longer awaited.
	c.reportDone(tk, tk.attempts[0], contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "late"})
	assert.Equal(t, contracts.TaskReportFailed, tk.view.ParentTasks[0].ReportStatus)
	assert.NotEqual(t, "late", tk.view.ParentTasks[0].ReportMD)
	_ = lease
}

// twoReports is an execution waiting for its new plan with the reports of the
// Tasks "api" and "web" in flight, that of "api" queued first.
func twoReports(t *testing.T) (*Circuit, *work.Queue, *execution) {
	t.Helper()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	c := New(q, time.Now)
	tk := &execution{view: contracts.ExecutionView{ID: "T-1", Status: contracts.ExecutionAwaitingPlan}}
	for i, task := range []string{"api", "web"} {
		item := []string{"R-1", "R-2"}[i]
		require.NoError(t, q.Enqueue(context.Background(), work.WorkItem{ID: item, Kind: contracts.KindTaskReport, MaxAttempts: 2}))
		tk.view.ParentTasks = append(tk.view.ParentTasks,
			contracts.ExecutionParentTask{ID: task, Status: contracts.ParentTaskMerged, ReportStatus: contracts.TaskReportRunning})
		tk.attempts = append(tk.attempts, &attempt{itemID: item, stepID: stepTaskReport, kind: contracts.KindTaskReport, task: task})
		c.byItem[item] = "T-1"
	}
	c.executions["T-1"] = tk
	return c, q, tk
}

func reportStatuses(tk *execution) []string {
	var out []string
	for _, pt := range tk.view.ParentTasks {
		out = append(out, pt.ReportStatus)
	}
	return out
}

// A report in flight is not displaced by the later one of another Task: its
// result is applied.
func TestAnEarlierTaskReportIsAppliedWithAnotherInFlight(t *testing.T) {
	c, _, tk := twoReports(t)
	c.reportDone(tk, tk.attempts[0], contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "api listo"})
	assert.Equal(t, []string{contracts.TaskReportDone, contracts.TaskReportRunning}, reportStatuses(tk))
	assert.Equal(t, "api listo", tk.view.ParentTasks[0].ReportMD)
	c.reportDone(tk, tk.attempts[1], contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "web listo"})
	assert.Equal(t, []string{contracts.TaskReportDone, contracts.TaskReportDone}, reportStatuses(tk))
	assert.Equal(t, "web listo", tk.view.ParentTasks[1].ReportMD)
}

// So is its failure, whether the runner reports it or the item just ends.
func TestAnEarlierTaskReportFailsWithAnotherInFlight(t *testing.T) {
	c, _, tk := twoReports(t)
	c.reportFailed(tk, tk.attempts[0], "agent_failed", "the CLI died")
	assert.Equal(t, []string{contracts.TaskReportFailed, contracts.TaskReportRunning}, reportStatuses(tk))
	assert.Contains(t, tk.view.ParentTasks[0].ReportReason, "the CLI died")

	c, q, tk := twoReports(t)
	_, err := q.Cancel(context.Background(), "R-1")
	require.NoError(t, err)
	c.reconcileReports(context.Background(), tk)
	assert.Equal(t, []string{contracts.TaskReportFailed, contracts.TaskReportRunning}, reportStatuses(tk))
}

// A report retried while that of another Task runs takes only its own new
// result; the other one still takes its own.
func TestATaskReportRetriedWithAnotherInFlight(t *testing.T) {
	c, _, tk := twoReports(t)
	c.reportFailed(tk, tk.attempts[0], "agent_failed", "the CLI died")
	// The retry of "api" is now the latest call of the step.
	tk.view.ParentTasks[0].ReportStatus = contracts.TaskReportRunning
	retry := &attempt{itemID: "R-3", stepID: stepTaskReport, kind: contracts.KindTaskReport, task: "api"}
	tk.attempts = append(tk.attempts, retry)

	c.reportDone(tk, tk.attempts[0], contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "stale"})
	assert.Equal(t, []string{contracts.TaskReportRunning, contracts.TaskReportRunning}, reportStatuses(tk))
	c.reportDone(tk, tk.attempts[1], contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "web listo"})
	c.reportDone(tk, retry, contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, ReportMD: "api listo"})
	assert.Equal(t, []string{contracts.TaskReportDone, contracts.TaskReportDone}, reportStatuses(tk))
	assert.Equal(t, "api listo", tk.view.ParentTasks[0].ReportMD)
}

// Superseding fails every report in flight, not only the latest one.
func TestSupersedeFailsTheReportsOfEveryTask(t *testing.T) {
	c, _, tk := twoReports(t)
	view, err := c.Supersede(context.Background(), "T-1", "T-2")
	require.NoError(t, err)
	assert.Equal(t, []string{contracts.TaskReportFailed, contracts.TaskReportFailed}, reportStatuses(tk))
	for _, pt := range view.ParentTasks {
		assert.Contains(t, pt.ReportReason, "cancelled")
	}
}
