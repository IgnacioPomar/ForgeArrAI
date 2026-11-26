package legacycleanup_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/legacycleanup"
	"dor/internal/planning"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/store/storetest"
	"dor/internal/work"
	"dor/pkg/contracts"
)

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	svc  *planning.Service
	q    *db.Queries
	now  time.Time
	seq  int
}

func setup(t *testing.T) *env {
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	return &env{t: t, ctx: context.Background(), pool: pool, q: db.New(pool), now: time.Now().UTC().Truncate(time.Microsecond),
		svc: planning.New(pool, queue, planning.Config{}, time.Now, nil)}
}

func (e *env) cleaner() *legacycleanup.Cleaner {
	return legacycleanup.New(e.pool, e.reader, time.Now, nil)
}

// reader loads the stories as the server does, from the tasks in the database.
func (e *env) reader(ctx context.Context) (legacycleanup.Reader, error) {
	queue := work.New(store.NewWorkStore(e.pool), time.Now, time.Minute)
	tasks := circuit.New(queue, time.Now)
	if err := tasks.Restore(ctx, store.NewExecutionStore(e.pool)); err != nil {
		return nil, err
	}
	svc := planning.New(e.pool, queue, planning.Config{}, time.Now, nil)
	svc.SetExecutions(tasks)
	return svc, nil
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, sql, args...)
	require.NoError(e.t, err)
}

func (e *env) idea(status, taskID, lastRun string) string {
	e.t.Helper()
	v, err := e.svc.CreateStory(e.ctx, contracts.CreateStoryRequest{Title: "Story", Body: "Do it.", MaxRounds: 3})
	require.NoError(e.t, err)
	e.exec(`UPDATE stories SET status = $2, execution_id = $3, last_run_id = $4 WHERE id = $1`, v.ID, status, taskID, lastRun)
	return v.ID
}

// item inserts a work item in status.
func (e *env) item(id, status string) {
	e.t.Helper()
	e.exec(`INSERT INTO work_items (id, kind, status, available_at, output_schema) VALUES ($1, 'agent', $2, now(), '{}')`, id, status)
}

// flowDefinition is the flow pinned in the tasks of the fixtures.
const flowDefinition = `{"schema_version": 3, "policy": "development",
	"checks": {"unit-tests": {"type": "unit", "scope": "unit", "required": true}},
	"unit": [{"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
	         {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests"}],
	"final": [{"id": "integrate", "kind": "integrate"}],
	"tools": {"unit-tests": {"command": "go test", "evaluator": "go-test-json"}}}`

// task stores a task whose view has status, one unit and the progress of a
// flow, with the given executions.
func (e *env) task(id, ideaID, status string, created time.Time, items ...string) {
	e.t.Helper()
	view := contracts.ExecutionView{ID: id, StoryID: ideaID, Status: status, CreatedAt: created, UpdatedAt: created,
		Tasks:        []contracts.ExecutionTaskView{{ID: "sub", Title: "Sub"}},
		Flow:         &contracts.ExecutionFlowView{Stage: "unit", Steps: []contracts.FlowStepView{{ID: "implement", Stage: "unit", Kind: "agent", Status: "RUNNING"}}},
		PauseHistory: []contracts.ExecutionPause{{Reason: contracts.PauseGate}}}
	if status == contracts.ExecutionWaitingHuman {
		view.Pause = &contracts.ExecutionPause{Reason: contracts.PauseGate}
	}
	var execs []map[string]any
	for _, it := range items {
		execs = append(execs, map[string]any{"item_id": it, "step_id": "implement", "kind": "agent", "created_at": created})
	}
	rawView, err := json.Marshal(view)
	require.NoError(e.t, err)
	rawExecs, err := json.Marshal(execs)
	require.NoError(e.t, err)
	require.NoError(e.t, e.q.UpsertExecution(e.ctx, db.UpsertExecutionParams{ID: id, StoryID: ideaID, Req: json.RawMessage(`{"units":[{"id":"sub","title":"Sub"}],"flow":{"flow_id":"f","version":1,"definition":` + flowDefinition + `}}`), View: rawView,
		Attempts: rawExecs, CreatedAt: created, UpdatedAt: created}))
}

// run inserts an implementation run on item, with two transcript lines
// (one of them of attempt, when attempt is not zero).
func (e *env) run(id, ideaID, taskID, item, status string, attempt int64) {
	e.t.Helper()
	e.exec(`INSERT INTO skill_blobs (sha256, name, content) VALUES ('p', 'p', 'p') ON CONFLICT DO NOTHING`)
	e.exec(`INSERT INTO runs (id, story_id, kind, round, work_item_id, status, provider, story_version, prompt_sha256, schema_sha256, input, execution_id)
		VALUES ($1, $2, 'implementation', 0, $3, $4, 'claude', 1, 'p', 'p', '{}', $5)`, id, ideaID, item, status, taskID)
	e.exec(`INSERT INTO run_events (run_id, work_item_id, attempt, seq, ts, stream, line) VALUES ($1, $2, 1, 1, now(), 'claude', 'old line')`, id, item)
	if attempt != 0 {
		e.exec(`INSERT INTO run_events (run_id, work_item_id, attempt, seq, ts, stream, line, step_attempt_id) VALUES ($1, $2, 1, 2, now(), 'claude', 'new line', $3)`, id, item, attempt)
	}
}

func (e *env) attempt(runID, taskID, item string) int64 {
	e.t.Helper()
	a, err := e.q.InsertStepAttempt(e.ctx, db.InsertStepAttemptParams{RunID: runID, ExecutionID: taskID, TaskID: "sub", StepID: "implement", WorkItemID: item, LeaseAttempt: 1, StartedAt: e.now})
	require.NoError(e.t, err)
	return a.ID
}

func (e *env) ideaStatus(id string) string {
	e.t.Helper()
	var s string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT status FROM stories WHERE id = $1`, id).Scan(&s))
	return s
}

func (e *env) itemStatus(id string) string {
	e.t.Helper()
	var s string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT status FROM work_items WHERE id = $1`, id).Scan(&s))
	return s
}

func (e *env) runStatus(id string) string {
	e.t.Helper()
	var s string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT status FROM runs WHERE id = $1`, id).Scan(&s))
	return s
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx, sql, args...).Scan(&n))
	return n
}

func (e *env) taskDocs(id string) (view contracts.ExecutionView, raw map[string]json.RawMessage, execs string) {
	e.t.Helper()
	var v, x []byte
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT view, attempts FROM executions WHERE id = $1`, id).Scan(&v, &x))
	require.NoError(e.t, json.Unmarshal(v, &view))
	require.NoError(e.t, json.Unmarshal(v, &raw))
	return view, raw, string(x)
}

// An execution that was running when the new storage arrived ends as a
// failure: its items are not leased any more, its task is blocked, its run
// fails, its story is IMPLEMENTATION_FAILED, nothing is queued, its
// transcript goes, and what is read of the story stays. A second run changes
// nothing.
func TestCleanupEndsAnActiveLegacyExecution(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	e.item("T-old-u1-tests-r0", "READY")
	idea := e.idea(contracts.StoryImplementing, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionImplementing, old, "T-old-u1-implement-r0", "T-old-u1-tests-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunRunning, 0)
	items := e.count(`SELECT count(*) FROM work_items`)

	// Created after the new storage started: not touched.
	e.item("T-new-u1-implement-r0", "READY")
	e.task("T-new", "", contracts.ExecutionImplementing, e.now.Add(time.Hour), "T-new-u1-implement-r0")
	items++

	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, 1, counts.LegacyTasks)
	assert.Equal(t, 1, counts.TasksBlocked)
	assert.Equal(t, 1, counts.TasksEmptied)
	assert.Equal(t, 2, counts.WorkItemsFailed)
	assert.Equal(t, 1, counts.RunsFailed)
	assert.Equal(t, 1, counts.IdeasFailed)
	assert.Equal(t, 1, counts.RunEventsDeleted)
	assert.Equal(t, 1, counts.ReportsAdded)

	assert.Equal(t, "FAILED", e.itemStatus("T-old-u1-implement-r0"))
	assert.Equal(t, "FAILED", e.itemStatus("T-old-u1-tests-r0"))
	assert.Equal(t, "READY", e.itemStatus("T-new-u1-implement-r0"), "a task of the new storage is left alone")
	assert.Equal(t, contracts.RunFailed, e.runStatus("R-old"))
	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(idea))
	assert.Equal(t, items, e.count(`SELECT count(*) FROM work_items`), "nothing is queued")
	assert.Zero(t, e.count(`SELECT count(*) FROM work_items WHERE id LIKE 'T-old%' AND status IN ('READY', 'LEASED')`))
	assert.Zero(t, e.count(`SELECT count(*) FROM run_events WHERE run_id = 'R-old'`))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM implementation_reports WHERE run_id = 'R-old' AND outcome = 'failed'`))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM runs WHERE id = 'R-old'`), "no run is deleted")

	view, raw, execs := e.taskDocs("T-old")
	assert.Equal(t, contracts.ExecutionBlockedFailure, view.Status)
	assert.NotEmpty(t, view.BlockedReason)
	assert.Nil(t, view.Pause)
	assert.Len(t, view.Tasks, 1, "the units stay")
	assert.NotContains(t, raw, "flow")
	assert.NotContains(t, raw, "pause_history")
	assert.JSONEq(t, `[]`, execs)
	nv, _, _ := e.taskDocs("T-new")
	assert.Equal(t, contracts.ExecutionImplementing, nv.Status)
	assert.NotNil(t, nv.Flow)

	// The story still loads.
	_, err = e.svc.GetStory(e.ctx, idea)
	require.NoError(t, err)

	again, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, legacycleanup.Counts{LegacyTasks: 1, IdeasChecked: 1}, again)
}

// A dry run counts what a real run changes, and changes nothing.
func TestDryRunOnlyCounts(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	idea := e.idea(contracts.StoryPaused, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionWaitingHuman, old, "T-old-u1-implement-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunRunning, 0)

	dry, err := e.cleaner().Run(e.ctx, legacycleanup.Options{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 1, dry.TasksBlocked)
	assert.Equal(t, 1, dry.WorkItemsFailed)
	assert.Equal(t, 1, dry.RunsFailed)
	assert.Equal(t, 1, dry.IdeasFailed)
	assert.Equal(t, 1, dry.RunEventsDeleted)

	assert.Equal(t, "LEASED", e.itemStatus("T-old-u1-implement-r0"))
	assert.Equal(t, contracts.RunRunning, e.runStatus("R-old"))
	assert.Equal(t, contracts.StoryPaused, e.ideaStatus(idea))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM run_events`))
	view, raw, _ := e.taskDocs("T-old")
	assert.Equal(t, contracts.ExecutionWaitingHuman, view.Status)
	assert.Contains(t, raw, "flow")
	assert.Zero(t, e.count(`SELECT count(*) FROM implementation_reports`))

	real, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, dry, real)
}

// Finished work keeps the story readable; the transcripts of its attempts
// stay, those without attempt go, and a task that has attempts is never
// legacy.
func TestCleanupKeepsAttemptsAndFinishedStories(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-done-u1-implement-r0", "DONE")
	idea := e.idea(contracts.StoryImplementationFailed, "T-done", "R-done")
	e.task("T-done", idea, contracts.ExecutionBlockedError, old, "T-done-u1-implement-r0")
	e.run("R-done", idea, "T-done", "T-done-u1-implement-r0", contracts.RunFailed, 0)

	// Created before the cutoff but already tracked by attempts.
	e.item("T-mid-u1-implement-r0", "DONE")
	mid := e.idea(contracts.StoryDelivered, "T-mid", "R-mid")
	e.task("T-mid", mid, contracts.ExecutionDelivered, old, "T-mid-u1-implement-r0")
	e.run("R-mid", mid, "T-mid", "T-mid-u1-implement-r0", contracts.RunSucceeded, 0)
	attempt := e.attempt("R-mid", "T-mid", "T-mid-u1-implement-r0")
	e.exec(`INSERT INTO run_events (run_id, work_item_id, attempt, seq, ts, stream, line, step_attempt_id) VALUES ('R-mid', 'T-mid-u1-implement-r0', 1, 9, now(), 'claude', 'tracked', $1)`, attempt)

	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, 1, counts.LegacyTasks)
	assert.Zero(t, counts.TasksBlocked)
	assert.Zero(t, counts.RunsFailed)
	assert.Zero(t, counts.IdeasFailed)
	assert.Equal(t, 1, counts.TasksEmptied)
	assert.Equal(t, 2, counts.RunEventsDeleted, "the line of the run of T-done and the one of T-mid without attempt")

	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(idea))
	assert.Equal(t, contracts.ExecutionBlockedError, func() string { v, _, _ := e.taskDocs("T-done"); return v.Status }())
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM run_events WHERE step_attempt_id = $1`, attempt))
	_, raw, execs := e.taskDocs("T-mid")
	assert.Contains(t, raw, "flow", "a task with attempts is not legacy")
	assert.JSONEq(t, `[{"item_id": "T-mid-u1-implement-r0", "step_id": "implement", "kind": "agent", "created_at": "`+old.Format(time.RFC3339Nano)+`"}]`, execs)
}

// An integration in flight of a legacy task fails, its story can be
// integrated again, and the task keeps what that needs.
func TestCleanupFailsLegacyIntegrations(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-int-op1-prepare", "LEASED")
	idea := e.idea(contracts.StoryIntegrating, "T-int", "")
	view := contracts.ExecutionView{ID: "T-int", StoryID: idea, Status: contracts.ExecutionDelivered, CreatedAt: old, UpdatedAt: old,
		Flow:             &contracts.ExecutionFlowView{Stage: "final", Steps: []contracts.FlowStepView{}},
		StoryIntegration: &contracts.ExecutionStoryIntegration{OperationID: "IO-1", Status: contracts.IntegrationOpPreparing, Target: "main", StoryTip: "abc"}}
	rawView, err := json.Marshal(view)
	require.NoError(t, err)
	require.NoError(t, e.q.UpsertExecution(e.ctx, db.UpsertExecutionParams{ID: "T-int", StoryID: idea, Req: json.RawMessage(`{}`), View: rawView,
		Attempts: json.RawMessage(`[{"item_id":"T-int-op1-prepare","step_id":"integration_prepare","operation":"IO-1","kind":"integration_prepare","created_at":"2026-01-01T00:00:00Z"}]`), CreatedAt: old, UpdatedAt: old}))
	e.exec(`INSERT INTO story_branches (id, story_id, execution_id, generation, name, target, base_sha, tip_sha, status) VALUES ('IB-1', $1, 'T-int', 1, 'forge/story', 'main', 'a', 'b', 'ready')`, idea)
	e.exec(`INSERT INTO integration_operations (id, story_id, story_branch_id, strategy, target, story_tip, target_tip, status) VALUES ('IO-1', $1, 'IB-1', 'merge_no_ff', 'main', 'b', 'a', 'preparing')`, idea)

	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, 1, counts.IntegrationsFailed)
	assert.Equal(t, 1, counts.IdeasReadyToIntegrate)
	assert.Equal(t, 1, counts.TasksKept)
	assert.Zero(t, counts.TasksEmptied)
	assert.Equal(t, 1, counts.WorkItemsFailed)

	assert.Equal(t, contracts.StoryReadyToIntegrate, e.ideaStatus(idea))
	assert.Equal(t, "FAILED", e.itemStatus("T-int-op1-prepare"))
	var status, reason string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT status, reason FROM integration_operations WHERE id = 'IO-1'`).Scan(&status, &reason))
	assert.Equal(t, contracts.IntegrationOpFailed, status)
	assert.NotEmpty(t, reason)
	got, _, _ := e.taskDocs("T-int")
	require.NotNil(t, got.StoryIntegration)
	assert.Equal(t, contracts.IntegrationOpFailed, got.StoryIntegration.Status)
	assert.Equal(t, contracts.ExecutionDelivered, got.Status)
	assert.NotNil(t, got.Flow, "the flow of a task that can still be integrated stays")
}

// A story that does not load stops the cleanup before it changes anything.
func TestCleanupAbortsWhenAStoryDoesNotLoad(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	idea := e.idea(contracts.StoryImplementing, "T-old", "R-gone")
	e.task("T-old", idea, contracts.ExecutionImplementing, old, "T-old-u1-implement-r0")

	_, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was changed")
	assert.Equal(t, "LEASED", e.itemStatus("T-old-u1-implement-r0"))
	assert.Equal(t, contracts.StoryImplementing, e.ideaStatus(idea))
}

// A task that ended while its run was still active (the server stopped
// before closing it) does not leave its story implementing with no run.
func TestCleanupFailsTheStoryOfAFinishedTaskWithAnActiveRun(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	idea := e.idea(contracts.StoryImplementing, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionDelivered, old, "T-old-u1-implement-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunRunning, 0)
	paused := e.idea(contracts.StoryPaused, "T-old", "")

	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Zero(t, counts.TasksBlocked)
	assert.Equal(t, 1, counts.RunsFailed)
	assert.Equal(t, 2, counts.IdeasFailed)
	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(idea))
	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(paused))
	assert.Equal(t, contracts.RunFailed, e.runStatus("R-old"))
	view, _, _ := e.taskDocs("T-old")
	assert.Equal(t, contracts.ExecutionDelivered, view.Status)
}

// What is read of a story is never deleted: the plans, their questions and
// answers, the merge reports and the selections keep their rows, and the
// lines of the runs that are not implementations stay even without attempt.
func TestCleanupKeepsWhatTheStoriesAreReadFrom(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	idea := e.idea(contracts.StoryImplementing, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionImplementing, old, "T-old-u1-implement-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunRunning, 0)

	e.item("W-plan", "DONE")
	e.exec(`INSERT INTO runs (id, story_id, kind, round, work_item_id, status, provider, story_version, prompt_sha256, schema_sha256, input)
		VALUES ('R-plan', $1, 'plan', 1, 'W-plan', 'succeeded', 'claude', 1, 'p', 'p', '{}')`, idea)
	e.exec(`INSERT INTO run_events (run_id, attempt, seq, ts, stream, line) VALUES ('R-plan', 1, 1, now(), 'claude', 'plan line')`)
	e.exec(`INSERT INTO plan_versions (story_id, version, run_id, status, summary, plan_md) VALUES ($1, 1, 'R-plan', 'needs_answers', 's', 'p')`, idea)
	e.exec(`INSERT INTO questions (story_id, round, key, text) VALUES ($1, 1, 'k', 'q?')`, idea)
	e.exec(`INSERT INTO answers (story_id, round, question_key, free_text) VALUES ($1, 1, 'k', 'a')`, idea)
	e.exec(`INSERT INTO merge_reports (id, story_id, operation, operation_id, status) VALUES ('MR-1', $1, 'integration', 'IO-9', 'provisional')`, idea)
	e.exec(`INSERT INTO task_selections (story_id, plan_version, task_id, selection, status) VALUES ($1, 1, 'sub', '{}', 'ready')`, idea)

	tables := []string{"runs", "plan_versions", "questions", "answers", "merge_reports", "task_selections", "stories", "executions", "work_items"}
	before := map[string]int{}
	for _, tb := range tables {
		before[tb] = e.count(`SELECT count(*) FROM ` + tb)
	}
	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, 1, counts.RunEventsDeleted, "only the line of the implementation run")
	for _, tb := range tables {
		assert.Equal(t, before[tb], e.count(`SELECT count(*) FROM `+tb), tb)
	}
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM run_events WHERE run_id = 'R-plan'`))
}

// The check after the cleanup notices an active run, an open item, a line
// without attempt and a table that lost rows.
func TestCheckAfterReportsWhatIsLeft(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "DONE")
	idea := e.idea(contracts.StoryImplementationFailed, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionBlockedFailure, old, "T-old-u1-implement-r0", "T-old-u1-tests-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunFailed, 0)
	c := e.cleaner()
	legacy := []string{"T-old"}
	before, err := c.Snapshot(e.ctx)
	require.NoError(t, err)

	// A transcript line without attempt is left over.
	err = c.CheckAfter(e.ctx, legacy, e.now, before)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "transcript lines without attempt")
	e.exec(`DELETE FROM run_events`)
	require.NoError(t, c.CheckAfter(e.ctx, legacy, e.now, before))

	// A run still running and an item still leased.
	e.item("T-old-u1-tests-r0", "LEASED")
	e.exec(`UPDATE runs SET status = 'running' WHERE id = 'R-old'`)
	err = c.CheckAfter(e.ctx, legacy, e.now, before)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still queued or running")
	e.exec(`UPDATE runs SET status = 'failed' WHERE id = 'R-old'`)
	e.exec(`UPDATE work_items SET status = 'READY' WHERE id = 'T-old-u1-implement-r0'`)
	err = c.CheckAfter(e.ctx, legacy, e.now, before)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "work items of the legacy runs")
	e.exec(`UPDATE work_items SET status = 'DONE' WHERE id = 'T-old-u1-implement-r0'`)

	// A work item more than before (something was queued) and a table that
	// had more rows than now.
	e.item("W-extra", "DONE")
	err = c.CheckAfter(e.ctx, legacy, e.now, before)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "work items")
	again, err := c.Snapshot(e.ctx)
	require.NoError(t, err)
	again.Questions++
	err = c.CheckAfter(e.ctx, legacy, e.now, again)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "questions")
}

// An integration in flight of a task that is not legacy is not touched.
func TestCleanupLeavesIntegrationsOfNewTasks(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	other := e.idea(contracts.StoryImplementing, "T-old", "")
	e.task("T-old", other, contracts.ExecutionImplementing, old, "T-old-u1-implement-r0")

	e.item("T-new-op1-prepare", "LEASED")
	idea := e.idea(contracts.StoryIntegrating, "T-new", "")
	e.task("T-new", idea, contracts.ExecutionDelivered, e.now.Add(time.Hour), "T-new-op1-prepare")
	e.exec(`INSERT INTO story_branches (id, story_id, execution_id, generation, name, target, base_sha, tip_sha, status) VALUES ('IB-1', $1, 'T-new', 1, 'forge/story', 'main', 'a', 'b', 'ready')`, idea)
	e.exec(`INSERT INTO integration_operations (id, story_id, story_branch_id, strategy, target, story_tip, target_tip, status) VALUES ('IO-1', $1, 'IB-1', 'merge_no_ff', 'main', 'b', 'a', 'preparing')`, idea)

	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, 1, counts.LegacyTasks)
	assert.Zero(t, counts.IntegrationsFailed)
	assert.Equal(t, contracts.StoryIntegrating, e.ideaStatus(idea))
	assert.Equal(t, "LEASED", e.itemStatus("T-new-op1-prepare"))
	var status string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT status FROM integration_operations WHERE id = 'IO-1'`).Scan(&status))
	assert.Equal(t, contracts.IntegrationOpPreparing, status)
	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(other))
}

// Without the new storage (the migration is not recorded) nothing is
// treated as legacy: the cleanup stops instead of taking "now" as the cutoff.
func TestCleanupNeedsTheMigration(t *testing.T) {
	e := setup(t)
	e.item("T-old-u1-implement-r0", "LEASED")
	idea := e.idea(contracts.StoryImplementing, "T-old", "")
	e.task("T-old", idea, contracts.ExecutionImplementing, e.now.Add(-time.Hour), "T-old-u1-implement-r0")
	e.exec(`DELETE FROM goose_db_version WHERE version_id = 25`)

	_, err := e.cleaner().Run(e.ctx, legacycleanup.Options{DryRun: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "migration 25")
	assert.Equal(t, "LEASED", e.itemStatus("T-old-u1-implement-r0"))
}

// Starting the server after the migration queues an active old task again
// and its first lease gives it an attempt: it is still an old execution, and
// only the lines that belong to no attempt go.
func TestCleanupEndsAnOldActiveTaskThatAlreadyHasAnAttempt(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	e.item("T-old-u1-tests-r0", "READY")
	idea := e.idea(contracts.StoryImplementing, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionImplementing, old, "T-old-u1-implement-r0", "T-old-u1-tests-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunRunning, 0)
	attempt := e.attempt("R-old", "T-old", "T-old-u1-implement-r0")
	e.exec(`INSERT INTO run_events (run_id, work_item_id, attempt, seq, ts, stream, line, step_attempt_id) VALUES ('R-old', 'T-old-u1-implement-r0', 1, 7, now(), 'claude', 'tracked', $1)`, attempt)

	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, 1, counts.LegacyTasks)
	assert.Equal(t, 1, counts.TasksBlocked)
	assert.Equal(t, 1, counts.RunsFailed)
	assert.Equal(t, 1, counts.IdeasFailed)
	assert.Equal(t, 1, counts.RunEventsDeleted, "only the line without attempt")
	assert.Equal(t, 1, counts.TasksTracked, "it keeps what it recorded")
	assert.Zero(t, counts.TasksEmptied)
	assert.Zero(t, counts.TasksKept)
	assert.Equal(t, contracts.RunFailed, e.runStatus("R-old"))
	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(idea))
	assert.Equal(t, "FAILED", e.itemStatus("T-old-u1-implement-r0"))
	assert.Equal(t, "FAILED", e.itemStatus("T-old-u1-tests-r0"))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM run_events WHERE step_attempt_id = $1`, attempt))
	view, raw, execs := e.taskDocs("T-old")
	assert.Equal(t, contracts.ExecutionBlockedFailure, view.Status)

	// Its attempts are closed, and what it recorded of its steps stays, with
	// the step that ran marked failed: nothing shows as running.
	assert.Zero(t, e.count(`SELECT count(*) FROM step_attempts WHERE ended_at IS NULL`))
	assert.Contains(t, raw, "flow")
	require.NotNil(t, view.Flow)
	assert.Equal(t, "FAILED", view.Flow.Steps[0].Status)
	assert.NotEqual(t, "[]", execs)
	reader, err := e.reader(e.ctx)
	require.NoError(t, err)
	progress, err := reader.StoryProgress(e.ctx, idea)
	require.NoError(t, err)
	require.True(t, progress.HasExecutions)
	found := false
	for _, tk := range progress.Executions {
		for _, st := range tk.Steps {
			assert.NotEqual(t, contracts.ProgressRunning, st.Status, st.ID)
			for _, a := range st.Attempts {
				assert.NotNil(t, a.EndedAt, "attempt %d", a.ID)
			}
			if st.ID == "implement" {
				found = true
				assert.Equal(t, contracts.ProgressFailed, st.Status)
				assert.Len(t, st.Attempts, 1)
			}
		}
	}
	assert.True(t, found, "the blocked step is listed")
	if progress.Current != nil {
		assert.NotEqual(t, contracts.AttentionNone, progress.Current.Attention)
	}

	// Idempotent: blocked, it has attempts and is not legacy any more.
	again, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, legacycleanup.Counts{IdeasChecked: 1}, again)
}

// An implementation run that is queued or running ends even when no old task
// holds it (no task, a task that does not exist), with its item and its
// story; the run of a task of the new storage is not an old execution. The
// check after the cleanup sees any such run left.
func TestCleanupEndsRunsOfNoTask(t *testing.T) {
	e := setup(t)
	e.item("W-none", "READY")
	none := e.idea(contracts.StoryImplementing, "", "R-none")
	e.run("R-none", none, "", "W-none", contracts.RunQueued, 0)
	e.item("W-gone", "LEASED")
	gone := e.idea(contracts.StoryPaused, "T-gone", "R-gone")
	e.run("R-gone", gone, "T-gone", "W-gone", contracts.RunRunning, 0)
	e.item("W-new", "READY")
	fresh := e.idea(contracts.StoryImplementing, "T-new", "R-new")
	e.task("T-new", fresh, contracts.ExecutionImplementing, e.now.Add(time.Hour), "W-new")
	e.run("R-new", fresh, "T-new", "W-new", contracts.RunQueued, 0)

	// Attempts left open: of a run that is failed (the task of the attempt is
	// none of the old ones), of the item of a run that is failed (the run and
	// task of the attempt are not), and of the new storage, which stays.
	start := func(run, task, item string) int64 {
		a, err := e.q.InsertStepAttempt(e.ctx, db.InsertStepAttemptParams{RunID: run, ExecutionID: task, TaskID: "sub", StepID: "implement", WorkItemID: item, LeaseAttempt: 1, StartedAt: e.now})
		require.NoError(t, err)
		return a.ID
	}
	byRun, byItem, kept := start("R-none", "T-nowhere", "W-none"), start("R-new", "T-elsewhere", "W-gone"), start("R-new", "T-new", "W-new")

	// An idea that points to a task that does not exist does not load.
	e.exec(`UPDATE stories SET execution_id = '' WHERE id = $1`, gone)

	counts, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Zero(t, counts.LegacyTasks)
	assert.Equal(t, 2, counts.RunsFailed)
	assert.Equal(t, 2, counts.IdeasFailed)
	assert.Equal(t, 2, counts.WorkItemsFailed)
	assert.Equal(t, contracts.RunFailed, e.runStatus("R-none"))
	assert.Equal(t, contracts.RunFailed, e.runStatus("R-gone"))
	assert.Equal(t, "FAILED", e.itemStatus("W-none"))
	assert.Equal(t, "FAILED", e.itemStatus("W-gone"))
	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(none))
	assert.Equal(t, contracts.StoryImplementationFailed, e.ideaStatus(gone))
	assert.Equal(t, contracts.RunQueued, e.runStatus("R-new"))
	ended := func(id int64) bool {
		a, err := e.q.GetStepAttempt(e.ctx, id)
		require.NoError(t, err)
		return a.EndedAt != nil
	}
	assert.True(t, ended(byRun), "closed by its run")
	assert.True(t, ended(byItem), "closed by its work item")
	assert.False(t, ended(kept), "an attempt of the new storage stays open")
	assert.Equal(t, contracts.StoryImplementing, e.ideaStatus(fresh))
	assert.Equal(t, "READY", e.itemStatus("W-new"))

	c := e.cleaner()
	before, err := c.Snapshot(e.ctx)
	require.NoError(t, err)
	require.NoError(t, c.CheckAfter(e.ctx, nil, e.now, before))
	e.exec(`UPDATE runs SET status = 'running' WHERE id = 'R-none'`)
	err = c.CheckAfter(e.ctx, nil, e.now, before)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "old executions")
}

// The check after the cleanup notices an attempt left open by the work it
// ended: of a legacy task, or of a run the cleanup failed.
func TestCheckAfterReportsOpenAttempts(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "DONE")
	idea := e.idea(contracts.StoryImplementationFailed, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionBlockedFailure, old, "T-old-u1-implement-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunFailed, 0)
	c := e.cleaner()
	before, err := c.Snapshot(e.ctx)
	require.NoError(t, err)
	e.exec(`DELETE FROM run_events`)
	require.NoError(t, c.CheckAfter(e.ctx, []string{"T-old"}, e.now, before))

	attempt := e.attempt("R-old", "T-old", "T-old-u1-implement-r0")
	err = c.CheckAfter(e.ctx, []string{"T-old"}, e.now, before)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "step attempts of ended work are still open")

	// Of a run the cleanup failed, whatever its task.
	e.exec(`UPDATE step_attempts SET execution_id = 'T-other' WHERE id = $1`, attempt)
	require.NoError(t, c.CheckAfter(e.ctx, []string{"T-old"}, e.now, before))
	e.exec(`UPDATE runs SET error_kind = 'legacy_cleanup' WHERE id = 'R-old'`)
	require.Error(t, c.CheckAfter(e.ctx, []string{"T-old"}, e.now, before))
}

// A dry run reports the tasks that already have attempts and leaves their
// attempts open; the real run closes them.
func TestDryRunWithATaskThatHasAttempts(t *testing.T) {
	e := setup(t)
	old := e.now.Add(-time.Hour)
	e.item("T-old-u1-implement-r0", "LEASED")
	idea := e.idea(contracts.StoryImplementing, "T-old", "R-old")
	e.task("T-old", idea, contracts.ExecutionImplementing, old, "T-old-u1-implement-r0")
	e.run("R-old", idea, "T-old", "T-old-u1-implement-r0", contracts.RunRunning, 0)
	attempt := e.attempt("R-old", "T-old", "T-old-u1-implement-r0")
	open := func() int {
		return e.count(`SELECT count(*) FROM step_attempts WHERE id = $1 AND ended_at IS NULL`, attempt)
	}

	dry, err := e.cleaner().Run(e.ctx, legacycleanup.Options{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 1, dry.TasksTracked)
	assert.Zero(t, dry.TasksEmptied)
	assert.Equal(t, 1, dry.TasksBlocked)
	assert.Equal(t, 1, open(), "a dry run closes nothing")
	view, _, _ := e.taskDocs("T-old")
	assert.Equal(t, contracts.ExecutionImplementing, view.Status)

	real, err := e.cleaner().Run(e.ctx, legacycleanup.Options{})
	require.NoError(t, err)
	assert.Equal(t, dry, real)
	assert.Zero(t, open())
}

// The integration of the view ends whichever name the view stored it with:
// story_integration, idea_integration (stored before the agile vocabulary) or
// both (the new one wins). The view is written back with the new name only.
func TestCleanupFailsLegacyIntegrationsInEveryViewFormat(t *testing.T) {
	for name, mutate := range map[string]func(m map[string]json.RawMessage){
		"new key": func(m map[string]json.RawMessage) {},
		"old key": func(m map[string]json.RawMessage) {
			m["idea_integration"] = m["story_integration"]
			delete(m, "story_integration")
		},
		"both keys": func(m map[string]json.RawMessage) {
			m["idea_integration"] = json.RawMessage(`{"operation_id":"IO-0","status":"done","target":"main","idea_tip":"zzz"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			old := e.now.Add(-time.Hour)
			e.item("T-int-op1-prepare", "LEASED")
			idea := e.idea(contracts.StoryIntegrating, "T-int", "")
			view := contracts.ExecutionView{ID: "T-int", StoryID: idea, Status: contracts.ExecutionDelivered, CreatedAt: old, UpdatedAt: old,
				Flow:             &contracts.ExecutionFlowView{Stage: "final", Steps: []contracts.FlowStepView{}},
				StoryIntegration: &contracts.ExecutionStoryIntegration{OperationID: "IO-1", Status: contracts.IntegrationOpPreparing, Target: "main", StoryTip: "abc"}}
			rawView, err := json.Marshal(view)
			require.NoError(t, err)
			var m map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(rawView, &m))
			mutate(m)
			rawView, err = json.Marshal(m)
			require.NoError(t, err)
			require.NoError(t, e.q.UpsertExecution(e.ctx, db.UpsertExecutionParams{ID: "T-int", StoryID: idea, Req: json.RawMessage(`{}`), View: rawView,
				Attempts: json.RawMessage(`[{"item_id":"T-int-op1-prepare","step_id":"integration_prepare","operation":"IO-1","kind":"integration_prepare","created_at":"2026-01-01T00:00:00Z"}]`), CreatedAt: old, UpdatedAt: old}))
			e.exec(`INSERT INTO story_branches (id, story_id, execution_id, generation, name, target, base_sha, tip_sha, status) VALUES ('IB-1', $1, 'T-int', 1, 'forge/story', 'main', 'a', 'b', 'ready')`, idea)
			e.exec(`INSERT INTO integration_operations (id, story_id, story_branch_id, strategy, target, story_tip, target_tip, status) VALUES ('IO-1', $1, 'IB-1', 'merge_no_ff', 'main', 'b', 'a', 'preparing')`, idea)

			_, err = e.cleaner().Run(e.ctx, legacycleanup.Options{})
			require.NoError(t, err)
			got, _, _ := e.taskDocs("T-int")
			require.NotNil(t, got.StoryIntegration)
			assert.Equal(t, "IO-1", got.StoryIntegration.OperationID)
			assert.Equal(t, contracts.IntegrationOpFailed, got.StoryIntegration.Status)

			var raw map[string]json.RawMessage
			var stored string
			require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT view::text FROM executions WHERE id = 'T-int'`).Scan(&stored))
			require.NoError(t, json.Unmarshal([]byte(stored), &raw))
			assert.Contains(t, raw, "story_integration")
			assert.NotContains(t, raw, "idea_integration")
		})
	}
}
