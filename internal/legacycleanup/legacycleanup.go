// Package legacycleanup retires the operational history of the executions
// that predate step_attempts: it ends what is still running of them, deletes
// their transcripts and the records of their steps, and keeps everything a
// story is read from (ideas, versions, plans, questions, answers, runs,
// reports, merge reports and selections). It is run by hand, once, with the
// server stopped (see cmd/server legacy-history-cleanup), and again it
// changes nothing.
//
// A task is legacy when it was created before the migration that created
// step_attempts was applied and none of its steps has an attempt: the new
// storage knows nothing of it.
package legacycleanup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// stepAttemptsMigration is the version of the migration that created
// step_attempts.
const stepAttemptsMigration = 25

// errDryRun ends the transaction of a dry run, which writes nothing.
var errDryRun = errors.New("legacycleanup: dry run")

// Reader is what the checks load of a story, as the API serves it.
type Reader interface {
	GetStory(ctx context.Context, id string) (contracts.StoryView, error)
	ListReports(ctx context.Context, ideaID string) ([]contracts.ImplementationReportView, error)
	MergeReports(ctx context.Context, ideaID string) ([]contracts.MergeReport, error)
	StoryProgress(ctx context.Context, ideaID string) (contracts.StoryProgressView, error)
}

var _ Reader = (*planning.Service)(nil)

// ReaderFactory builds a Reader from the state of the database at that
// moment: the one after the cleanup must not remember the tasks as they were.
type ReaderFactory func(ctx context.Context) (Reader, error)

// Options of a cleanup.
type Options struct {
	// DryRun only counts what would change: the changes run in a transaction
	// that is rolled back.
	DryRun bool
	// Cutoff is when the new storage started; tasks created after it are
	// never legacy. Zero: when the migration that created it was applied.
	Cutoff time.Time
}

// Counts of what a cleanup changed, or would change in a dry run.
type Counts struct {
	LegacyTasks           int // tasks without attempts, created before the cutoff
	TasksBlocked          int // not finished: BLOCKED_FAILURE
	TasksEmptied          int // finished: executions, pause history and flow progress dropped
	TasksKept             int // finished, but their idea can still be integrated: left as they are
	TasksTracked          int // already using the new storage: their step progress and executions are kept
	WorkItemsFailed       int
	RunsFailed            int
	IdeasFailed           int // IMPLEMENTING or PAUSED → IMPLEMENTATION_FAILED
	IntegrationsFailed    int // in flight → failed; their idea is READY_TO_INTEGRATE again
	RunEventsDeleted      int
	IdeasChecked          int
	ReportsAdded          int // implementation reports of the runs failed here
	IdeasReadyToIntegrate int
}

// Cleaner runs the cleanup.
type Cleaner struct {
	pool   *pgxpool.Pool
	reader ReaderFactory
	now    func() time.Time
	log    *slog.Logger
}

// New returns a Cleaner on pool; reader builds the Reader of the checks.
func New(pool *pgxpool.Pool, reader ReaderFactory, now func() time.Time, log *slog.Logger) *Cleaner {
	if log == nil {
		log = slog.Default()
	}
	return &Cleaner{pool: pool, reader: reader, now: now, log: log}
}

// Run checks that every story loads, retires the legacy history in one
// transaction and checks again. A failed check before changes nothing; one
// after is an error the person must look at (the transaction is committed).
func (c *Cleaner) Run(ctx context.Context, opts Options) (Counts, error) {
	cutoff, err := c.cutoff(ctx, opts)
	if err != nil {
		return Counts{}, err
	}
	var counts Counts
	if counts.IdeasChecked, err = c.checkStories(ctx); err != nil {
		return counts, fmt.Errorf("check before the cleanup (nothing was changed): %w", err)
	}
	before, err := c.snapshot(ctx)
	if err != nil {
		return counts, err
	}

	var legacy []string
	err = store.InTx(ctx, c.pool, func(q *db.Queries) error {
		var err error
		if legacy, err = c.apply(ctx, q, cutoff, &counts); err != nil {
			return err
		}
		if opts.DryRun {
			return errDryRun
		}
		return nil
	})
	if opts.DryRun {
		if errors.Is(err, errDryRun) {
			return counts, nil
		}
		return counts, err
	}
	if err != nil {
		return counts, err
	}

	if _, err := c.checkStories(ctx); err != nil {
		return counts, fmt.Errorf("check after the cleanup (it was committed): %w", err)
	}
	if err := c.checkAfter(ctx, legacy, cutoff, before); err != nil {
		return counts, fmt.Errorf("check after the cleanup (it was committed): %w", err)
	}
	return counts, nil
}

// cutoff is the moment the new storage started.
func (c *Cleaner) cutoff(ctx context.Context, opts Options) (time.Time, error) {
	if !opts.Cutoff.IsZero() {
		return opts.Cutoff, nil
	}
	var at *time.Time
	err := c.pool.QueryRow(ctx, `SELECT max(tstamp) FROM goose_db_version WHERE version_id = $1 AND is_applied`, stepAttemptsMigration).Scan(&at)
	if err != nil {
		return time.Time{}, fmt.Errorf("when the migration %d was applied (start the server once to migrate the schema): %w", stepAttemptsMigration, err)
	}
	if at == nil {
		return time.Time{}, fmt.Errorf("the migration %d is not applied: start the server once to apply it", stepAttemptsMigration)
	}
	return *at, nil
}

// checkStories loads, for every idea, what the web reads of it: the idea
// with its versions, plans, questions and answers, its implementation
// reports, its merge reports and its progress. Every failure is reported.
func (c *Cleaner) checkStories(ctx context.Context) (int, error) {
	r, err := c.reader(ctx)
	if err != nil {
		return 0, err
	}
	q := db.New(c.pool)
	ids, err := q.ListStoryIDs(ctx)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, id := range ids {
		for _, step := range []struct {
			what string
			load func() error
		}{
			{"idea", func() error { _, err := r.GetStory(ctx, id); return err }},
			{"implementation reports", func() error { _, err := r.ListReports(ctx, id); return err }},
			{"merge reports", func() error { _, err := r.MergeReports(ctx, id); return err }},
			{"progress", func() error { _, err := r.StoryProgress(ctx, id); return err }},
		} {
			if err := step.load(); err != nil {
				errs = append(errs, fmt.Errorf("idea %s: %s: %w", id, step.what, err))
			}
		}
	}
	dangling, err := q.CountStoryReferences(ctx)
	if err != nil {
		return len(ids), err
	}
	if dangling > 0 {
		errs = append(errs, fmt.Errorf("%d ideas point to a last run or an execution task that does not exist", dangling))
	}
	return len(ids), errors.Join(errs...)
}

// rows are the counts of what the cleanup must not remove.
type rows struct {
	db.CountRowsRow
	workItems int64
}

func (c *Cleaner) snapshot(ctx context.Context) (rows, error) {
	q := db.New(c.pool)
	n, err := q.CountRows(ctx)
	if err != nil {
		return rows{}, err
	}
	w, err := q.CountWorkItems(ctx)
	return rows{CountRowsRow: n, workItems: w}, err
}

// checkAfter checks what the cleanup promises: nothing of the legacy tasks
// is running or queued, no line of a legacy transcript is left, nothing that
// is read was deleted and nothing was queued.
func (c *Cleaner) checkAfter(ctx context.Context, legacy []string, cutoff time.Time, before rows) error {
	q := db.New(c.pool)
	var errs []error
	active, err := q.CountActiveOldImplementationRuns(ctx, cutoff)
	if err != nil {
		return err
	}
	if active > 0 {
		errs = append(errs, fmt.Errorf("%d implementation runs of old executions are still queued or running", active))
	}
	open, err := q.CountOpenStepAttemptsOfOldWork(ctx, legacy)
	if err != nil {
		return err
	}
	if open > 0 {
		errs = append(errs, fmt.Errorf("%d step attempts of ended work are still open", open))
	}
	if len(legacy) > 0 {
		items, err := q.ListRunWorkItemsOfExecutions(ctx, legacy)
		if err != nil {
			return err
		}
		if open, err := q.CountOpenWorkItems(ctx, items); err != nil {
			return err
		} else if open > 0 {
			errs = append(errs, fmt.Errorf("%d work items of the legacy runs are still ready or leased", open))
		}
	}
	if n, err := q.CountLegacyRunEvents(ctx); err != nil {
		return err
	} else if n > 0 {
		errs = append(errs, fmt.Errorf("%d transcript lines without attempt are left", n))
	}
	after, err := c.snapshot(ctx)
	if err != nil {
		return err
	}
	for _, t := range []struct {
		name          string
		before, after int64
		grows         bool // reports of the failed runs are added
	}{
		{"runs", before.Runs, after.Runs, false},
		{"plan versions", before.PlanVersions, after.PlanVersions, false},
		{"questions", before.Questions, after.Questions, false},
		{"answers", before.Answers, after.Answers, false},
		{"implementation reports", before.Reports, after.Reports, true},
		{"merge reports", before.MergeReports, after.MergeReports, false},
		{"task selections", before.TaskSelections, after.TaskSelections, false},
		{"ideas", before.Stories, after.Stories, false},
		{"work items", before.workItems, after.workItems, false},
	} {
		if t.after < t.before || (!t.grows && t.after != t.before) {
			errs = append(errs, fmt.Errorf("%s: %d before, %d after the cleanup", t.name, t.before, t.after))
		}
	}
	return errors.Join(errs...)
}

// taskDoc is a legacy task as the cleanup edits it: the view keeps every
// field it does not touch.
type taskDoc struct {
	row        db.ListLegacyExecutionsRow
	view       map[string]json.RawMessage
	status     string
	executions []struct {
		ItemID string `json:"item_id"`
	}
	changed bool
}

func (d *taskDoc) set(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d.view[key] = raw
	d.changed = true
	return nil
}

func (d *taskDoc) drop(key string) {
	if _, ok := d.view[key]; ok {
		delete(d.view, key)
		d.changed = true
	}
}

// terminal reports whether a task ended: nothing of it runs or waits.
func terminal(status string) bool {
	return status == contracts.ExecutionDelivered || status == contracts.ExecutionTestsGreen || status == circuit.ExecutionTestsFailed ||
		status == contracts.ExecutionSuperseded || strings.HasPrefix(status, "BLOCKED")
}

// apply does the cleanup in q's transaction and returns the legacy tasks.
func (c *Cleaner) apply(ctx context.Context, q *db.Queries, cutoff time.Time, counts *Counts) ([]string, error) {
	if err := q.LockLegacyCleanup(ctx); err != nil {
		return nil, err
	}
	now := c.now().UTC().Truncate(time.Microsecond)
	rowsOfTasks, err := q.ListLegacyExecutions(ctx, cutoff)
	if err != nil {
		return nil, err
	}
	docs := make([]*taskDoc, 0, len(rowsOfTasks))
	ids := make([]string, 0, len(rowsOfTasks))
	byID := map[string]*taskDoc{}
	for _, r := range rowsOfTasks {
		d := &taskDoc{row: r, view: map[string]json.RawMessage{}}
		if err := json.Unmarshal(r.View, &d.view); err != nil {
			return nil, fmt.Errorf("task %s: view: %w", r.ID, err)
		}
		if err := json.Unmarshal(r.Attempts, &d.executions); err != nil {
			return nil, fmt.Errorf("task %s: executions: %w", r.ID, err)
		}
		_ = json.Unmarshal(d.view["status"], &d.status)
		docs = append(docs, d)
		ids = append(ids, r.ID)
		byID[r.ID] = d
	}
	counts.LegacyTasks = len(docs)

	// Work items nobody finished, of the executions and of the runs.
	var items []string
	for _, d := range docs {
		for _, e := range d.executions {
			items = append(items, e.ItemID)
		}
	}
	runItems, err := q.ListRunWorkItemsOfExecutions(ctx, ids)
	if err != nil {
		return nil, err
	}
	items = append(items, runItems...)
	n, err := q.FailOpenWorkItems(ctx, items)
	if err != nil {
		return nil, err
	}
	counts.WorkItemsFailed = int(n)

	// Runs: none stays queued or running.
	reason := "the execution predates the records of its steps and was ended by legacy-history-cleanup: execute the story again"
	active, err := q.ListActiveOldImplementationRuns(ctx, db.ListActiveOldImplementationRunsParams{ExecutionIds: ids, Cutoff: cutoff})
	if err != nil {
		return nil, err
	}
	var failedRuns, runItems2 []string
	for _, r := range active {
		failedRuns, runItems2 = append(failedRuns, r.ID), append(runItems2, r.WorkItemID)
		if _, err := q.FailLegacyRun(ctx, db.FailLegacyRunParams{ID: r.ID, ErrorKind: "legacy_cleanup", Message: reason, EndedAt: &now}); err != nil {
			return nil, err
		}
		counts.RunsFailed++
		added, err := q.InsertLegacyCleanupReport(ctx, db.InsertLegacyCleanupReportParams{
			ID: "IR-" + r.ID, StoryID: r.StoryID, RunID: r.ID, CreatedAt: now,
			ContentMd: "# Implementation report\n\nOutcome: failed.\n\n" + reason + ".\n",
		})
		if err != nil {
			return nil, err
		}
		counts.ReportsAdded += int(added)
	}
	if len(runItems2) > 0 {
		more, err := q.FailOpenWorkItems(ctx, runItems2)
		if err != nil {
			return nil, err
		}
		counts.WorkItemsFailed += int(more)
	}
	// No attempt stays open, as when a run ends in the circuit.
	if _, err := q.EndOpenStepAttemptsOfOldWork(ctx, db.EndOpenStepAttemptsOfOldWorkParams{
		EndedAt: &now, RunIds: failedRuns, ExecutionIds: ids, WorkItemIds: append(items, runItems2...),
	}); err != nil {
		return nil, err
	}

	// Integrations in flight: failed, and the idea can be integrated again.
	ops, err := q.ListIntegrationOperationsInFlightOfExecutions(ctx, ids)
	if err != nil {
		return nil, err
	}
	integrating, err := q.ListStoriesOfExecutionsInStatus(ctx, db.ListStoriesOfExecutionsInStatusParams{Statuses: []string{contracts.StoryIntegrating}, ExecutionIds: ids})
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		opReason := "the integration predates the records of its steps and was ended by legacy-history-cleanup: integrate again"
		if _, err := q.FailIntegrationOperation(ctx, db.FailIntegrationOperationParams{ID: op.ID, Reason: opReason, UpdatedAt: now}); err != nil {
			return nil, err
		}
		counts.IntegrationsFailed++
		for _, idea := range integrating {
			if idea.ID != op.StoryID {
				continue
			}
			if err := q.SetStoryStatusUnarchived(ctx, db.SetStoryStatusUnarchivedParams{ID: idea.ID, Status: contracts.StoryReadyToIntegrate,
				StatusReason: fmt.Sprintf("integration %s ended failed: %s", op.ID, opReason), UpdatedAt: now}); err != nil {
				return nil, err
			}
			counts.IdeasReadyToIntegrate++
		}
		// The task holds the operation too: it must not go on "in flight".
		if branch, err := q.GetStoryBranch(ctx, op.StoryBranchID); err == nil {
			if d := byID[branch.ExecutionID]; d != nil {
				if err := failTaskIntegration(d, op.ID, opReason); err != nil {
					return nil, err
				}
			}
		} else if !store.IsNoRows(err) {
			return nil, err
		}
	}

	tracked, err := q.ListExecutionIDsWithAttempts(ctx, ids)
	if err != nil {
		return nil, err
	}
	withAttempts := map[string]bool{}
	for _, id := range tracked {
		withAttempts[id] = true
	}

	// Tasks that did not end are blocked; one that already has attempts keeps
	// the progress of its steps (the only record of the current unit), with
	// the step that was running marked failed.
	for _, d := range docs {
		if terminal(d.status) {
			continue
		}
		if err := d.set("status", contracts.ExecutionBlockedFailure); err != nil {
			return nil, err
		}
		if err := d.set("blocked_reason", reason); err != nil {
			return nil, err
		}
		d.drop("pause")
		d.status = contracts.ExecutionBlockedFailure
		if withAttempts[d.row.ID] {
			if err := failRunningSteps(d); err != nil {
				return nil, err
			}
		}
		counts.TasksBlocked++
	}
	// Whatever the state of its task, a story still implementing has no run
	// left: it fails, as its run did.
	failing, err := q.ListStoriesOfExecutionsInStatus(ctx, db.ListStoriesOfExecutionsInStatusParams{
		Statuses: []string{contracts.StoryImplementing, contracts.StoryPaused}, ExecutionIds: ids,
	})
	if err != nil {
		return nil, err
	}
	byRun, err := q.ListStoriesOfLastRunsInStatus(ctx, db.ListStoriesOfLastRunsInStatusParams{
		Statuses: []string{contracts.StoryImplementing, contracts.StoryPaused}, RunIds: failedRuns,
	})
	if err != nil {
		return nil, err
	}
	for _, idea := range byRun {
		if !slices.ContainsFunc(failing, func(i db.Story) bool { return i.ID == idea.ID }) {
			failing = append(failing, idea)
		}
	}
	for _, idea := range failing {
		if err := q.SetStoryStatusUnarchived(ctx, db.SetStoryStatusUnarchivedParams{ID: idea.ID, Status: contracts.StoryImplementationFailed,
			StatusReason: "the implementation failed (legacy_cleanup): " + reason, UpdatedAt: now}); err != nil {
			return nil, err
		}
		counts.IdeasFailed++
	}

	// What the idea of a task can still use to be integrated stays.
	integrable, err := q.ListStoriesOfExecutionsInStatus(ctx, db.ListStoriesOfExecutionsInStatusParams{
		Statuses: []string{contracts.StoryReadyToIntegrate, contracts.StoryIntegrating}, ExecutionIds: ids,
	})
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, idea := range integrable {
		keep[idea.ExecutionID] = true
	}

	// The operational history of the finished tasks goes; units stay.
	for _, d := range docs {
		switch {
		case keep[d.row.ID]:
			counts.TasksKept++
		case withAttempts[d.row.ID]:
			counts.TasksTracked++
		default:
			if d.empty() {
				counts.TasksEmptied++
			}
		}
		if !d.changed {
			continue
		}
		view, err := json.Marshal(d.view)
		if err != nil {
			return nil, err
		}
		execs := d.row.Attempts
		if !keep[d.row.ID] && !withAttempts[d.row.ID] {
			execs = json.RawMessage(`[]`)
		}
		if err := q.UpdateExecutionDocuments(ctx, db.UpdateExecutionDocumentsParams{ID: d.row.ID, View: view, Attempts: execs, UpdatedAt: now}); err != nil {
			return nil, err
		}
	}
	return ids, c.deleteEvents(ctx, q, counts)
}

// failRunningSteps marks failed the steps the progress of the flow of d shows
// running: the task was ended, nothing runs any more.
func failRunningSteps(d *taskDoc) error {
	raw, ok := d.view["flow"]
	if !ok || isEmpty(raw) {
		return nil
	}
	var flow map[string]json.RawMessage
	if err := json.Unmarshal(raw, &flow); err != nil {
		return err
	}
	var steps []map[string]json.RawMessage
	if err := json.Unmarshal(flow["steps"], &steps); err != nil {
		return nil
	}
	changed := false
	for _, s := range steps {
		if string(s["status"]) == `"RUNNING"` {
			s["status"] = json.RawMessage(`"FAILED"`)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	var err error
	if flow["steps"], err = json.Marshal(steps); err != nil {
		return err
	}
	return d.set("flow", flow)
}

// empty drops the executions, the pause history and the progress of the
// flow of a finished task and reports whether there was something to drop.
func (d *taskDoc) empty() bool {
	had := len(d.executions) > 0
	for _, k := range []string{"pause_history", "flow"} {
		if v, ok := d.view[k]; ok && !isEmpty(v) {
			had = true
		}
		d.drop(k)
	}
	if len(d.executions) > 0 {
		d.executions, d.changed = nil, true
	}
	return had
}

func isEmpty(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null" || s == "[]"
}

// failTaskIntegration ends, in the view of the task, the integration the
// operation ended.
func failTaskIntegration(d *taskDoc, operation, reason string) error {
	// The view is written with story_integration; one stored before the agile
	// vocabulary has idea_integration. The new key wins when both are there.
	raw, ok := d.view["story_integration"]
	if !ok {
		raw, ok = d.view["idea_integration"]
	}
	if !ok {
		return nil
	}
	var in map[string]json.RawMessage
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	var id string
	_ = json.Unmarshal(in["operation_id"], &id)
	if id != operation {
		return nil
	}
	for k, v := range map[string]string{"status": contracts.IntegrationOpFailed, "reason": reason} {
		b, _ := json.Marshal(v)
		in[k] = b
	}
	d.drop("idea_integration")
	return d.set("story_integration", in)
}

// deleteEvents deletes the transcript lines of the implementation runs that
// belong to no attempt.
func (c *Cleaner) deleteEvents(ctx context.Context, q *db.Queries, counts *Counts) error {
	n, err := q.DeleteLegacyRunEvents(ctx)
	counts.RunEventsDeleted = int(n)
	return err
}

// Format is the summary the command prints.
func (c Counts) Format(dryRun bool) string {
	verb := "changed"
	if dryRun {
		verb = "would change"
	}
	lines := []string{
		fmt.Sprintf("stories checked:               %d", c.IdeasChecked),
		fmt.Sprintf("legacy tasks:                  %d", c.LegacyTasks),
		fmt.Sprintf("  blocked (BLOCKED_FAILURE):   %d", c.TasksBlocked),
		fmt.Sprintf("  history emptied:             %d", c.TasksEmptied),
		fmt.Sprintf("  kept (idea can integrate):   %d", c.TasksKept),
		fmt.Sprintf("  kept (have step attempts):   %d", c.TasksTracked),
		fmt.Sprintf("work items failed:             %d", c.WorkItemsFailed),
		fmt.Sprintf("implementation runs failed:    %d (reports added: %d)", c.RunsFailed, c.ReportsAdded),
		fmt.Sprintf("stories IMPLEMENTATION_FAILED: %d", c.IdeasFailed),
		fmt.Sprintf("integrations failed:           %d (stories READY_TO_INTEGRATE again: %d)", c.IntegrationsFailed, c.IdeasReadyToIntegrate),
		fmt.Sprintf("transcript lines deleted:      %d", c.RunEventsDeleted),
	}
	return fmt.Sprintf("legacy-history-cleanup: what it %s\n%s\n", verb, strings.Join(slices.Clone(lines), "\n"))
}
