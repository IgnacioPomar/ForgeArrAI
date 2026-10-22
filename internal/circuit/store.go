package circuit

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// Record is the persisted form of a task: the request, the view and the
// executions as JSON documents.
type Record struct {
	ID       string
	StoryID  string
	Req      json.RawMessage
	View     json.RawMessage
	Attempts json.RawMessage
	// BudgetEvents are the budget events of the task not yet saved: a store
	// that indexes them (unit_budget_events) adds them with the task.
	BudgetEvents []contracts.TaskBudgetEvent
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Store persists tasks so that the circuit survives a restart.
type Store interface {
	Save(ctx context.Context, rec Record) error
	// List returns every task, oldest first.
	List(ctx context.Context) ([]Record, error)
}

// MemStore is an in-memory Store.
type MemStore struct {
	mu   sync.Mutex
	recs map[string]Record
}

func NewMemStore() *MemStore { return &MemStore{recs: map[string]Record{}} }

func (s *MemStore) Save(_ context.Context, rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recs[rec.ID] = rec
	return nil
}

func (s *MemStore) List(context.Context) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.recs))
	for _, r := range s.recs {
		out = append(out, r)
	}
	sortRecords(out)
	return out, nil
}

// attemptDoc is the JSON form of an execution.
type attemptDoc struct {
	ItemID       string          `json:"item_id"`
	StepID       string          `json:"step_id"`
	Task         string          `json:"task,omitempty"`
	Kind         string          `json:"kind"`
	Round        int             `json:"round"`
	TargetCommit string          `json:"target_commit"`
	Output       json.RawMessage `json:"output,omitempty"`
	Outcome      string          `json:"outcome"`
	ErrorKind    string          `json:"error_kind"`
	Message      string          `json:"message"`
	FeedbackFrom string          `json:"feedback_from,omitempty"`
	PromptRef    string          `json:"prompt_ref,omitempty"`
	PromptSha256 string          `json:"prompt_sha256,omitempty"`
	CheckAttempt int             `json:"check_attempt,omitempty"`
	CheckScope   string          `json:"check_scope,omitempty"`
	Phase        string          `json:"integrate_phase,omitempty"`
	Gate         string          `json:"gate,omitempty"`
	Operation    string          `json:"operation,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	EndedAt      *time.Time      `json:"ended_at,omitempty"`
}

func (c *Circuit) record(t *execution) (Record, error) {
	req, err := json.Marshal(t.req)
	if err != nil {
		return Record{}, err
	}
	view, err := json.Marshal(t.view)
	if err != nil {
		return Record{}, err
	}
	docs := make([]attemptDoc, 0, len(t.attempts))
	for _, e := range t.attempts {
		docs = append(docs, e.doc())
	}
	execs, err := json.Marshal(docs)
	if err != nil {
		return Record{}, err
	}
	return Record{ID: t.view.ID, StoryID: t.req.StoryID, Req: req, View: view, Attempts: execs, CreatedAt: t.view.CreatedAt, UpdatedAt: t.view.UpdatedAt}, nil
}

// save ends a transition of t: it derives the fields that follow from the
// evidence and persists t when the circuit has a store.
func (c *Circuit) save(ctx context.Context, t *execution) error {
	t.derive()
	if c.store == nil {
		return nil
	}
	rec, err := c.record(t)
	if err != nil {
		return err
	}
	rec.BudgetEvents = t.view.BudgetEvents[min(t.budgetSaved, len(t.view.BudgetEvents)):]
	if err := c.store.Save(ctx, rec); err != nil {
		return err
	}
	t.budgetSaved = len(t.view.BudgetEvents)
	return nil
}

// Restore attaches store and loads the tasks it holds. Call it once, before
// serving.
func (c *Circuit) Restore(ctx context.Context, store Store) error {
	recs, err := store.List(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.store = store
	for _, rec := range recs {
		t := &execution{}
		var docs []attemptDoc
		if err := contracts.DecodeStoredRequest(rec.Req, &t.req); err != nil {
			return err
		}
		if err := json.Unmarshal(rec.View, &t.view); err != nil {
			return err
		}
		t.view.Lifecycle = contracts.EffectiveLifecycle(t.view.Lifecycle)
		if err := json.Unmarshal(rec.Attempts, &docs); err != nil {
			return err
		}
		for _, d := range docs {
			e := d.attempt()
			t.attempts = append(t.attempts, e)
			c.byItem[e.itemID] = t.view.ID
		}
		t.budgetSaved = len(t.view.BudgetEvents)
		c.restoreFlow(t)
		c.executions[t.view.ID] = t
		c.order = append(c.order, t.view.ID)
	}
	return nil
}

func sortRecords(recs []Record) {
	sort.Slice(recs, func(i, j int) bool {
		if !recs[i].CreatedAt.Equal(recs[j].CreatedAt) {
			return recs[i].CreatedAt.Before(recs[j].CreatedAt)
		}
		return recs[i].ID < recs[j].ID
	})
}

func (e *attempt) doc() attemptDoc {
	return attemptDoc{ItemID: e.itemID, StepID: e.stepID, Task: e.task, Kind: e.kind, Round: e.round, TargetCommit: e.targetCommit,
		Output: e.output, Outcome: e.outcome, ErrorKind: e.errorKind, Message: e.message, FeedbackFrom: e.feedbackFrom, PromptRef: e.promptRef, PromptSha256: e.promptSha256,
		CheckAttempt: e.checkAttempt, CheckScope: e.scope, Phase: e.phase, Gate: e.gate, Operation: e.operation, CreatedAt: e.createdAt, EndedAt: e.endedAt}
}

func (d attemptDoc) attempt() *attempt {
	return &attempt{itemID: d.ItemID, stepID: d.StepID, task: d.Task, kind: contracts.NormalizeRunnerKind(d.Kind), round: d.Round, targetCommit: d.TargetCommit,
		output: d.Output, outcome: d.Outcome, errorKind: d.ErrorKind, message: d.Message, feedbackFrom: d.FeedbackFrom, promptRef: d.PromptRef, promptSha256: d.PromptSha256,
		checkAttempt: d.CheckAttempt, scope: d.CheckScope, phase: d.Phase, gate: d.Gate, operation: d.Operation, createdAt: d.CreatedAt, endedAt: d.EndedAt}
}

// restoreFlow rebuilds the flow of a restored task from its request: a v2
// flow pinned before schema v3 runs on with the legacy policy, and the
// configuration hashes of its checks are recomputed from the pinned request
// (see restoreEvidence). A task persisted before flows gets its progress
// from its executions; one whose flow cannot be rebuilt keeps its state but
// no longer advances.
func (c *Circuit) restoreFlow(t *execution) {
	maxCorrections := t.view.MaxCorrections
	flow, err := newFlowRun(t.req, maxCorrections, true)
	if err != nil {
		return
	}
	t.flow = flow
	if t.view.Flow == nil {
		t.view.Flow = flow.legacyProgress(t)
	} else {
		flow.completeProgress(t.view.Flow)
	}
	c.restoreEvidence(t)
}

// UnmarshalJSON reads the attempts stored before the agile vocabulary (unit,
// the gates publish_unit and finalize_idea).
func (d *attemptDoc) UnmarshalJSON(data []byte) error {
	type plain attemptDoc
	if err := contracts.DecodeCompat(data, (*plain)(d), false); err != nil {
		return err
	}
	d.Gate = workflowdef.NormalizeGate(d.Gate)
	return nil
}
