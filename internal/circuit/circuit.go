// Package circuit orchestrates a development task in memory: implementation
// by an agent, tests on the delivered commit and a bounded number of
// corrections resumed in the same agent session. It decides transitions
// deterministically; it never runs agents or tools.
package circuit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"dor/internal/gitname"
	"dor/internal/work"
	"dor/pkg/contracts"
)

var (
	ErrNotFound = errors.New("circuit: task not found")
	ErrInvalid  = errors.New("circuit: invalid task")
)

const (
	StepImplement = "implement"
	StepFix       = "fix"
	StepTests     = "tests"
	// StepIntegrate brings the final commit into the base branch of the
	// runner repository before the task ends (CreateTaskRequest.Integrate).
	StepIntegrate = "integrate"

	// TaskTestsFailed ends a command-only task whose command failed.
	TaskTestsFailed = "TESTS_FAILED"

	defaultMaxCorrections = 3
	defaultAgentType      = "implementer"
	itemMaxAttempts       = 2
)

var (
	toolSchema      = work.Schema{Required: []string{"outcome", "target_commit"}, Properties: map[string]string{"outcome": "string", "target_commit": "string", "exit_code": "integer"}}
	agentSchema     = work.Schema{Required: []string{"outcome", "commit", "session_id", "handoff"}, Properties: map[string]string{"outcome": "string", "commit": "string", "session_id": "string", "handoff": "object"}}
	integrateSchema = work.Schema{Required: []string{"outcome", "mode", "branch", "commit"}, Properties: map[string]string{"outcome": "string", "mode": "string", "branch": "string", "commit": "string", "commits": "integer"}}
)

type execution struct {
	itemID       string
	stepID       string
	unit         string // id of the unit of development, if any
	kind         string
	round        int
	targetCommit string
	output       json.RawMessage
	outcome      string
	errorKind    string
	message      string
	createdAt    time.Time
	endedAt      *time.Time
}

type task struct {
	view       contracts.TaskView
	req        contracts.CreateTaskRequest
	executions []*execution
}

// Circuit holds tasks in memory. Each transition happens under one mutex,
// together with the work item it enqueues.
type Circuit struct {
	mu     sync.Mutex
	queue  *work.Queue
	clock  func() time.Time
	tasks  map[string]*task
	order  []string
	byItem map[string]string // work item id -> task id
	store  Store             // nil: tasks are kept in memory only
}

func New(queue *work.Queue, clock func() time.Time) *Circuit {
	return &Circuit{queue: queue, clock: clock, tasks: map[string]*task{}, byItem: map[string]string{}}
}

// Create validates the request and enqueues the first step.
func (c *Circuit) Create(ctx context.Context, req contracts.CreateTaskRequest) (contracts.TaskView, error) {
	if req.Spec == "" && len(req.TestCommand) == 0 {
		return contracts.TaskView{}, fmt.Errorf("%w: test_command is required without a spec", ErrInvalid)
	}
	if req.Spec == "" && len(req.Units) > 0 {
		return contracts.TaskView{}, fmt.Errorf("%w: units require a spec", ErrInvalid)
	}
	if req.Evaluator == "" {
		req.Evaluator = contracts.EvaluatorExitCode
	}
	if req.Evaluator != contracts.EvaluatorExitCode && req.Evaluator != contracts.EvaluatorGoTestJSON {
		return contracts.TaskView{}, fmt.Errorf("%w: unknown evaluator %q", ErrInvalid, req.Evaluator)
	}
	if req.BaseRef == "" {
		req.BaseRef = "HEAD"
	}
	if req.AgentType == "" {
		req.AgentType = defaultAgentType
	}
	if req.Branch != "" && !gitname.Valid(req.Branch) {
		return contracts.TaskView{}, fmt.Errorf("%w: invalid branch name %q", ErrInvalid, req.Branch)
	}
	maxCorrections := defaultMaxCorrections
	if req.MaxCorrections != nil {
		if *req.MaxCorrections < 0 {
			return contracts.TaskView{}, fmt.Errorf("%w: max_corrections must be >= 0", ErrInvalid)
		}
		maxCorrections = *req.MaxCorrections
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	id := "T-" + randomHex(4)
	branch := gitname.Prefix + id
	if req.Branch != "" {
		branch = c.uniqueBranchLocked(req.Branch)
	}
	t := &task{req: req, view: contracts.TaskView{
		ID:             id,
		IdeaID:         req.IdeaID,
		Model:          req.Model,
		RepoPath:       req.RepoPath,
		RepoURL:        req.RepoURL,
		Branch:         branch,
		BaseRef:        req.BaseRef,
		MaxCorrections: maxCorrections,
		Units:          unitViews(req.Units),
		CreatedAt:      now,
		UpdatedAt:      now,
	}}
	var err error
	if req.Spec == "" {
		t.view.Status = contracts.TaskTesting
		err = c.enqueueTests(ctx, t, "")
	} else {
		t.view.Status = contracts.TaskImplementing
		t.view.SessionID = newUUID()
		if u := t.unit(); u != nil {
			u.Status, u.SessionID = contracts.UnitImplementing, t.view.SessionID
		}
		err = c.enqueueAgent(ctx, t, StepImplement, nil)
	}
	if err != nil {
		return contracts.TaskView{}, err
	}
	if err := c.save(ctx, t); err != nil {
		return contracts.TaskView{}, err
	}
	c.tasks[id] = t
	c.order = append(c.order, id)
	return c.viewLocked(ctx, t), nil
}

// Get returns the task with every execution.
func (c *Circuit) Get(ctx context.Context, id string) (contracts.TaskView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tasks[id]
	if !ok {
		return contracts.TaskView{}, ErrNotFound
	}
	return c.viewLocked(ctx, t), nil
}

// List returns every task, oldest first.
func (c *Circuit) List(ctx context.Context) []contracts.TaskView {
	c.mu.Lock()
	defer c.mu.Unlock()
	views := make([]contracts.TaskView, 0, len(c.order))
	for _, id := range c.order {
		views = append(views, c.viewLocked(ctx, c.tasks[id]))
	}
	return views
}

// ResultAccepted applies the transition for a newly stored result. It must
// not be called for replayed results.
func (c *Circuit) ResultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.resultAccepted(ctx, workItemID, output)
	if t, _ := c.lookup(workItemID); t != nil {
		if serr := c.save(ctx, t); err == nil {
			err = serr
		}
	}
	return err
}

func (c *Circuit) resultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error {
	t, ex := c.lookup(workItemID)
	if t == nil {
		return nil // not a task item
	}
	item, err := c.queue.Get(ctx, workItemID)
	if err != nil {
		return err
	}
	now := c.clock()
	ex.output = output
	ex.endedAt = &now
	t.view.UpdatedAt = now

	switch ex.stepID {
	case StepImplement, StepFix:
		var out contracts.AgentOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		t.view.OwnerRunner = item.RunnerID
		t.view.LastCommit = out.Commit
		t.view.LastHandoff = out.Handoff
		t.view.GreenCommit = "" // a new commit invalidates any earlier green
		if out.SessionID != "" {
			t.view.SessionID = out.SessionID
		}
		if u := t.unit(); u != nil {
			u.Commit, u.Handoff, u.Status = out.Commit, out.Handoff, contracts.UnitTesting
			u.SessionID = t.view.SessionID
			if u.BaseCommit == "" {
				u.BaseCommit = out.UnitBase
			}
		}
		if len(t.req.TestCommand) == 0 {
			return c.unitDone(ctx, t)
		}
		t.view.Status = contracts.TaskTesting
		return c.enqueueTests(ctx, t, out.Commit)

	case StepTests:
		var out contracts.ToolOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		if t.req.Spec != "" && out.TargetCommit != t.view.LastCommit {
			ex.message = "stale: tested commit is not the latest delivery"
			return nil
		}
		switch out.Outcome {
		case contracts.OutcomeTestsPassed:
			t.view.GreenCommit = out.TargetCommit
			t.view.BlockedReason = ""
			return c.unitDone(ctx, t)
		case contracts.OutcomeTestsFailed:
			if t.req.Spec == "" {
				t.view.Status = TaskTestsFailed
				return nil
			}
			// The correction limit applies to each unit: Round restarts
			// with every unit.
			if t.view.Round >= t.view.MaxCorrections {
				t.view.Status = contracts.TaskBlockedCorrectionLimit
				t.view.BlockedReason = unitPrefix(t) + fmt.Sprintf("tests still failing after %d corrections; human intervention required", t.view.Round)
				t.failUnit()
				return nil
			}
			t.view.Round++
			t.view.Status = contracts.TaskCorrecting
			if u := t.unit(); u != nil {
				u.Round, u.Status = t.view.Round, contracts.UnitCorrecting
			}
			return c.enqueueAgent(ctx, t, StepFix, &out)
		default:
			t.view.Status = contracts.TaskBlockedExecutionError
			t.view.BlockedReason = unitPrefix(t) + "tool execution error: " + out.Classification
			t.failUnit()
		}

	case StepIntegrate:
		var out contracts.IntegrateOutput
		if err := json.Unmarshal(output, &out); err != nil {
			return err
		}
		ex.outcome = out.Outcome
		t.view.Integration = &out
		t.view.Status = finalStatus(t)
	}
	return nil
}

// FailureRecorded updates the task after the queue recorded a typed failure.
func (c *Circuit) FailureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.failureRecorded(ctx, sub, message)
	if t, _ := c.lookup(sub.WorkItemID); t != nil {
		if serr := c.save(ctx, t); err == nil {
			err = serr
		}
	}
	return err
}

func (c *Circuit) failureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error {
	t, ex := c.lookup(sub.WorkItemID)
	if t == nil {
		return nil
	}
	item, err := c.queue.Get(ctx, sub.WorkItemID)
	if err != nil {
		return err
	}
	now := c.clock()
	ex.errorKind = sub.ErrorKind
	ex.message = message
	t.view.UpdatedAt = now
	if item.Status == work.ItemFailed {
		ex.endedAt = &now
		t.view.Status = contracts.TaskBlockedFailure
		t.view.BlockedReason = fmt.Sprintf("%s failed: %s", ex.stepID, sub.ErrorKind)
		if ex.stepID != StepIntegrate {
			t.view.BlockedReason = unitPrefix(t) + t.view.BlockedReason
			t.failUnit()
		}
	}
	return nil
}

func (c *Circuit) lookup(workItemID string) (*task, *execution) {
	t, ok := c.tasks[c.byItem[workItemID]]
	if !ok {
		return nil, nil
	}
	for _, ex := range t.executions {
		if ex.itemID == workItemID {
			return t, ex
		}
	}
	return nil, nil
}

func (c *Circuit) workspace(t *task) *contracts.Workspace {
	return &contracts.Workspace{RepoPath: t.view.RepoPath, RepoURL: t.view.RepoURL, Branch: t.view.Branch, BaseRef: t.view.BaseRef, ContextRepos: t.req.ContextRepos}
}

func (c *Circuit) enqueueAgent(ctx context.Context, t *task, step string, failed *contracts.ToolOutput) error {
	spec := &contracts.AgentSpec{AgentType: t.req.AgentType, Model: t.req.Model, Spec: t.req.Spec, SessionID: t.view.SessionID, TestCommand: t.req.TestCommand}
	input := t.view.BaseRef
	affinity := ""
	if u := t.unit(); u != nil {
		// Each unit runs with its own model and effort in a session of its
		// own; from the second one on, in the worktree of the owner runner,
		// on top of the green commit of the previous unit.
		if u.Model != "" {
			spec.Model = u.Model
		}
		spec.Effort = u.Effort
		spec.SessionID = u.SessionID
		spec.Unit = &contracts.AgentUnit{ID: u.ID, Title: u.Title, Index: t.view.CurrentUnit + 1, Total: len(t.view.Units), Spec: t.req.Units[t.view.CurrentUnit].Spec}
		spec.UnitBase = u.BaseCommit
		spec.PreviousUnits = previousUnits(t)
		if t.view.CurrentUnit > 0 {
			input = u.BaseCommit
			affinity = t.view.OwnerRunner
		}
	}
	if failed != nil {
		spec.Resume = true
		spec.PreviousHandoff = t.view.LastHandoff
		spec.TestedCommit = failed.TargetCommit
		spec.Diagnostics = diagnostics(failed)
		input = failed.TargetCommit
		affinity = t.view.OwnerRunner // the session lives on this runner
	}
	action := contracts.RunnerAction{Agent: spec}
	return c.enqueue(ctx, t, step, "agent", input, affinity, agentSchema, action)
}

func (c *Circuit) enqueueTests(ctx context.Context, t *task, commit string) error {
	tool := &contracts.ToolSpec{
		Command:        t.req.TestCommand,
		Dir:            t.req.TestDir,
		TimeoutSeconds: t.req.TimeoutSeconds,
		Evaluator:      t.req.Evaluator,
		TargetCommit:   commit,
	}
	input := commit
	if input == "" {
		input = t.view.BaseRef
	}
	// Tests run in the worktree of the runner that holds the delivery.
	return c.enqueue(ctx, t, StepTests, "tool", input, t.view.OwnerRunner, toolSchema, contracts.RunnerAction{Tool: tool})
}

// unitDone ends the current unit with its delivered (or green) commit and
// starts the next one from it, or finishes the task after the last one. A
// task without units finishes at once.
func (c *Circuit) unitDone(ctx context.Context, t *task) error {
	u := t.unit()
	if u == nil {
		return c.finish(ctx, t)
	}
	u.Status = contracts.UnitDone
	if t.view.CurrentUnit+1 >= len(t.view.Units) {
		return c.finish(ctx, t)
	}
	base := u.Commit
	t.view.CurrentUnit++
	next := t.unit()
	next.BaseCommit, next.SessionID, next.Status = base, newUUID(), contracts.UnitImplementing
	t.view.SessionID = next.SessionID
	t.view.Round = 0
	t.view.Status = contracts.TaskImplementing
	return c.enqueueAgent(ctx, t, StepImplement, nil)
}

// finish ends a task whose last commit is delivered (or green): with the
// integrate step it first goes through INTEGRATING.
func (c *Circuit) finish(ctx context.Context, t *task) error {
	if !t.req.Integrate || t.req.Spec == "" {
		t.view.Status = finalStatus(t)
		return nil
	}
	commit := t.view.GreenCommit
	if commit == "" {
		commit = t.view.LastCommit
	}
	t.view.Status = contracts.TaskIntegrating
	t.view.Integration = nil
	spec := &contracts.IntegrateSpec{TargetBranch: t.view.BaseRef, Commit: commit, Units: len(t.view.Units)}
	// The branch and its worktree live on the runner that delivered.
	return c.enqueue(ctx, t, StepIntegrate, contracts.KindIntegrate, commit, t.view.OwnerRunner, integrateSchema, contracts.RunnerAction{Integrate: spec})
}

// finalStatus is TESTS_GREEN for a task with a green commit, DELIVERED
// otherwise.
func finalStatus(t *task) string {
	if t.view.GreenCommit != "" {
		return contracts.TaskTestsGreen
	}
	return contracts.TaskDelivered
}

func (c *Circuit) enqueue(ctx context.Context, t *task, step, kind, input, affinity string, schema work.Schema, action contracts.RunnerAction) error {
	capability := ""
	switch {
	case kind == "agent" && affinity == "":
		// The first agent item picks the runner that will own the
		// worktree, where every later unit runs: it must run every model
		// of the task.
		capability = implementCapability(t.models()...)
	case kind == "agent":
		capability = implementCapability(action.Agent.Model)
	case kind == contracts.KindIntegrate:
		capability = contracts.CapabilityIntegrate
	}
	round := t.view.Round
	itemID := fmt.Sprintf("%s-%s-r%d", t.view.ID, step, round)
	unit := ""
	if u := t.unit(); u != nil && step != StepIntegrate {
		unit = u.ID
		itemID = fmt.Sprintf("%s-u%d-%s-r%d", t.view.ID, t.view.CurrentUnit+1, step, round)
	}
	action.TaskID = t.view.ID
	action.StepID = step
	action.Round = round
	action.MaxCorrections = t.view.MaxCorrections
	action.Workspace = c.workspace(t)
	payload, err := json.Marshal(action)
	if err != nil {
		return err
	}
	err = c.queue.Enqueue(ctx, work.WorkItem{
		ID:               itemID,
		PhaseStepID:      step,
		Kind:             kind,
		InputGitCommit:   input,
		MaxAttempts:      itemMaxAttempts,
		OutputSchema:     schema,
		AffinityRunnerID: affinity,
		Capability:       capability,
		Payload:          payload,
	})
	if err != nil {
		return err
	}
	target := input
	if kind == "agent" && step == StepImplement {
		target = ""
	}
	t.executions = append(t.executions, &execution{itemID: itemID, stepID: step, unit: unit, kind: kind, round: round, targetCommit: target, createdAt: c.clock()})
	c.byItem[itemID] = t.view.ID
	return nil
}

// viewLocked joins task state with the queue state of each execution. A work
// item that failed silently (lease expired with no attempts left) blocks the
// task here.
func (c *Circuit) viewLocked(ctx context.Context, t *task) contracts.TaskView {
	view := t.view
	view.Executions = make([]contracts.ExecutionView, 0, len(t.executions))
	for _, ex := range t.executions {
		ev := contracts.ExecutionView{
			WorkItemID:   ex.itemID,
			StepID:       ex.stepID,
			Unit:         ex.unit,
			Kind:         ex.kind,
			Round:        ex.round,
			TargetCommit: ex.targetCommit,
			Outcome:      ex.outcome,
			Output:       ex.output,
			ErrorKind:    ex.errorKind,
			Message:      ex.message,
			CreatedAt:    ex.createdAt,
			EndedAt:      ex.endedAt,
		}
		if item, err := c.queue.Get(ctx, ex.itemID); err == nil {
			ev.Status = strings.ToLower(string(item.Status))
			ev.RunnerID = item.RunnerID
			ev.Attempt = item.AttemptCount
			if item.Status == work.ItemFailed && ex.errorKind == "" && isActive(view.Status) {
				ev.ErrorKind = "lease_expired"
				view.Status = contracts.TaskBlockedFailure
				view.BlockedReason = ex.stepID + " failed: lease expired with no attempts left"
				if ex.unit != "" {
					view.BlockedReason = unitPrefix(t) + view.BlockedReason
					t.failUnit()
				}
				t.view.Status, t.view.BlockedReason = view.Status, view.BlockedReason
				_ = c.save(ctx, t)
			}
		}
		view.Executions = append(view.Executions, ev)
	}
	view.Units = slices.Clone(t.view.Units)
	return view
}

func isActive(status string) bool {
	switch status {
	case contracts.TaskImplementing, contracts.TaskTesting, contracts.TaskCorrecting, contracts.TaskIntegrating:
		return true
	}
	return false
}

func diagnostics(out *contracts.ToolOutput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Command: %s\nExit code: %d\nClassification: %s\n", strings.Join(out.Command, " "), out.ExitCode, out.Classification)
	if out.LogsRef != "" {
		fmt.Fprintf(&b, "Full logs: %s\n", out.LogsRef)
	}
	b.WriteString("\n")
	b.WriteString(out.Diagnostic)
	return b.String()
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// TaskOfItem returns the id of the task that owns a work item, or "" when
// the item is not a task item.
func (c *Circuit) TaskOfItem(workItemID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byItem[workItemID]
}

// uniqueBranchLocked returns name, or name_2, name_3… when another task
// already works on it: a task executed again after a failure must not reuse
// the branch of the previous one, which the runner would take as it is.
func (c *Circuit) uniqueBranchLocked(name string) string {
	used := map[string]bool{}
	for _, t := range c.tasks {
		used[t.view.Branch] = true
	}
	candidate := name
	for n := 2; used[candidate]; n++ {
		candidate = fmt.Sprintf("%s_%d", name, n)
	}
	return candidate
}

// unit returns the current unit of development, or nil for a task without
// units.
func (t *task) unit() *contracts.TaskUnitView {
	if t.view.CurrentUnit < 0 || t.view.CurrentUnit >= len(t.view.Units) {
		return nil
	}
	return &t.view.Units[t.view.CurrentUnit]
}

// failUnit marks the current unit as failed.
func (t *task) failUnit() {
	if u := t.unit(); u != nil {
		u.Status = contracts.UnitFailed
	}
}

// models lists every distinct model the task runs agents with: the model of
// each unit, or of the task for a unit without one.
func (t *task) models() []string {
	if len(t.view.Units) == 0 {
		return []string{t.req.Model}
	}
	var out []string
	for _, u := range t.view.Units {
		m := u.Model
		if m == "" {
			m = t.req.Model
		}
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// implementCapability is the capability to run every one of models. The CLI
// default model ("") requires nothing, as before units.
func implementCapability(models ...string) string {
	var caps []string
	for _, m := range models {
		if m != "" {
			caps = append(caps, contracts.ModelCapability(contracts.CapabilityImplement, m))
		}
	}
	return work.Capabilities(caps...)
}

// unitPrefix names the current unit in a blocked reason ("" without units).
func unitPrefix(t *task) string {
	u := t.unit()
	if u == nil {
		return ""
	}
	return fmt.Sprintf("unit %d/%d (%s): ", t.view.CurrentUnit+1, len(t.view.Units), u.Title)
}

func unitViews(units []contracts.TaskUnit) []contracts.TaskUnitView {
	if len(units) == 0 {
		return nil
	}
	views := make([]contracts.TaskUnitView, 0, len(units))
	seen := map[string]bool{}
	for i, u := range units {
		id := u.ID
		if id == "" || seen[id] {
			id = fmt.Sprintf("unit_%d", i+1)
		}
		seen[id] = true
		views = append(views, contracts.TaskUnitView{ID: id, Title: u.Title, Model: u.Model, Effort: u.Effort, Status: contracts.UnitPending})
	}
	return views
}

// previousUnits summarises the units before the current one: title, commit
// and the first line of their handoff summary, so the prompt stays short
// with many units.
func previousUnits(t *task) []contracts.UnitSummary {
	var out []contracts.UnitSummary
	for _, u := range t.view.Units[:t.view.CurrentUnit] {
		var h struct {
			Summary string `json:"summary"`
		}
		_ = json.Unmarshal(u.Handoff, &h)
		summary, _, _ := strings.Cut(strings.TrimSpace(h.Summary), "\n")
		if len(summary) > 300 {
			summary = summary[:300] + "…"
		}
		out = append(out, contracts.UnitSummary{ID: u.ID, Title: u.Title, Commit: u.Commit, Summary: summary})
	}
	return out
}
