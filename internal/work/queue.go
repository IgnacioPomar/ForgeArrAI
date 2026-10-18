// Package work implements the persistent work queue: claiming ready work
// items under a lease, renewing it, and accepting results or typed failures.
// Persistence is behind Store; PostgreSQL claims with FOR UPDATE SKIP LOCKED.
package work

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrNoWork        = errors.New("work: no work available")
	ErrNotFound      = errors.New("work: work item not found")
	ErrLeaseExpired  = errors.New("work: lease expired")
	ErrLeaseNotHeld  = errors.New("work: lease held by another runner")
	ErrInputMismatch = errors.New("work: input commit does not match the lease")
	ErrInvalidResult = errors.New("work: result does not match the output schema")
	ErrDuplicate     = errors.New("work: work item already exists")
)

type ItemStatus string

const (
	ItemReady  ItemStatus = "READY"
	ItemLeased ItemStatus = "LEASED"
	ItemDone   ItemStatus = "DONE"
	ItemFailed ItemStatus = "FAILED"
)

type WorkItem struct {
	ID             string
	PhaseStepID    string
	Kind           string
	Status         ItemStatus
	RunnerID       string
	LeaseExpiresAt time.Time
	AvailableAt    time.Time
	InputGitCommit string
	AttemptCount   int
	MaxAttempts    int
	OutputSchema   Schema
	// AffinityRunnerID restricts claiming to one runner, e.g. the one that
	// holds the agent session a correction must resume.
	AffinityRunnerID string
	// Capability, when set, restricts claiming to runners that announced it.
	// Several capabilities joined by CapabilitySep are all required (see
	// Capabilities).
	Capability string
	// CancelRequested asks the runner holding the lease to stop.
	CancelRequested bool
	// Payload is the opaque action specification handed to the runner.
	Payload json.RawMessage
}

type Lease struct {
	WorkItemID     string
	RunnerID       string
	Kind           string
	ExpiresAt      time.Time
	InputGitCommit string
	Attempt        int
	Payload        json.RawMessage
	// CancelRequested is reported on heartbeats so the runner stops.
	CancelRequested bool
}

// Attempt, when non-zero, must match the current attempt: a result from an
// older attempt is rejected even if it comes from the same runner.
type ResultSubmission struct {
	WorkItemID     string
	RunnerID       string
	Attempt        int
	InputGitCommit string
	IdempotencyKey string
	Output         json.RawMessage
}

// Receipt identifies the stored result version. Replayed is true when the
// idempotency key had already been accepted and nothing new was stored.
type Receipt struct {
	WorkItemID    string
	ResultVersion int
	Replayed      bool
}

type FailureSubmission struct {
	WorkItemID string
	RunnerID   string
	Attempt    int
	ErrorKind  string
	Retryable  bool
	// Metrics are those of an agent invocation that failed (contracts.FailureMetrics, JSON).
	Metrics json.RawMessage
}

type Queue struct {
	store    Store
	clock    func() time.Time
	leaseTTL time.Duration
}

func New(store Store, clock func() time.Time, leaseTTL time.Duration) *Queue {
	return &Queue{store: store, clock: clock, leaseTTL: leaseTTL}
}

// Enqueue adds a new READY item.
func (q *Queue) Enqueue(ctx context.Context, item WorkItem) error {
	item.Status = ItemReady
	if item.AvailableAt.IsZero() {
		item.AvailableAt = q.clock()
	}
	return q.store.Insert(ctx, item)
}

// Get returns the current state of an item.
func (q *Queue) Get(ctx context.Context, id string) (WorkItem, error) {
	return q.store.Get(ctx, id)
}

// outputReader is a Store that returns the results it stored.
type outputReader interface {
	LatestOutput(ctx context.Context, workItemID string) (json.RawMessage, error)
}

// LatestOutput returns the newest result stored for an item, so that a
// transition lost to a restart can be applied again. ErrNotFound when there
// is none, or the store cannot return it.
func (q *Queue) LatestOutput(ctx context.Context, id string) (json.RawMessage, error) {
	r, ok := q.store.(outputReader)
	if !ok {
		return nil, ErrNotFound
	}
	return r.LatestOutput(ctx, id)
}

// Claim leases the next available item (READY with available_at <= now, or
// LEASED with an expired lease) to runnerID and increments its attempt count.
// A lease is expired when now >= its expiry. A retryable failure makes the
// item available again immediately (no backoff yet).
func (q *Queue) Claim(ctx context.Context, runnerID string) (*Lease, error) {
	return q.ClaimFor(ctx, runnerID, nil)
}

// ClaimFor is Claim restricted to items whose capability is in caps (or
// empty). nil caps means a runner that announced nothing: any item.
func (q *Queue) ClaimFor(ctx context.Context, runnerID string, caps []string) (*Lease, error) {
	now := q.clock()
	item, err := q.store.ClaimNext(ctx, runnerID, caps, now, now.Add(q.leaseTTL))
	if err != nil {
		return nil, err
	}
	return leaseOf(item), nil
}

// Heartbeat renews an active lease held by runnerID.
func (q *Queue) Heartbeat(ctx context.Context, workItemID, runnerID string) (*Lease, error) {
	return q.HeartbeatAttempt(ctx, workItemID, runnerID, 0)
}

// HeartbeatAttempt renews the lease of a specific attempt (0 skips the check).
func (q *Queue) HeartbeatAttempt(ctx context.Context, workItemID, runnerID string, attempt int) (*Lease, error) {
	now := q.clock()
	var renewed WorkItem
	err := q.store.Update(ctx, workItemID, func(item *WorkItem) error {
		if err := checkLease(item, runnerID, attempt, now); err != nil {
			return err
		}
		item.LeaseExpiresAt = now.Add(q.leaseTTL)
		renewed = *item
		return nil
	})
	if err != nil {
		return nil, err
	}
	return leaseOf(renewed), nil
}

// Complete accepts a result. A repeated idempotency key for the same work item
// returns the original receipt, even after the lease ended. Otherwise the lease must be active and held by the runner, the
// input commit must match the lease and the output must match the schema.
func (q *Queue) Complete(ctx context.Context, sub ResultSubmission) (Receipt, error) {
	now := q.clock()
	return q.store.CompleteItem(ctx, sub.WorkItemID, sub.IdempotencyKey, sub.Output, func(item *WorkItem) error {
		if err := checkLease(item, sub.RunnerID, sub.Attempt, now); err != nil {
			return err
		}
		if sub.InputGitCommit != item.InputGitCommit {
			return ErrInputMismatch
		}
		return ValidateOutput(item.OutputSchema, sub.Output)
	})
}

// Fail records a typed failure. Retryable failures below MaxAttempts return
// the item to READY; otherwise it becomes FAILED.
func (q *Queue) Fail(ctx context.Context, sub FailureSubmission) error {
	now := q.clock()
	return q.store.Update(ctx, sub.WorkItemID, func(item *WorkItem) error {
		if err := checkLease(item, sub.RunnerID, sub.Attempt, now); err != nil {
			return err
		}
		item.RunnerID = ""
		item.LeaseExpiresAt = time.Time{}
		if sub.Retryable && (item.MaxAttempts <= 0 || item.AttemptCount < item.MaxAttempts) {
			item.Status = ItemReady
			item.AvailableAt = now
			return nil
		}
		item.Status = ItemFailed
		return nil
	})
}

// Cancel stops an item. A READY item fails at once (immediate is true); a
// LEASED one is flagged and the runner learns it on its next heartbeat. Done
// or failed items are left as they are.
func (q *Queue) Cancel(ctx context.Context, workItemID string) (immediate bool, err error) {
	err = q.store.Update(ctx, workItemID, func(item *WorkItem) error {
		switch item.Status {
		case ItemReady:
			item.Status = ItemFailed
			item.CancelRequested = true
			immediate = true
		case ItemLeased:
			item.CancelRequested = true
		}
		return nil
	})
	return immediate, err
}

// CheckAttempt reports whether runnerID holds (or held, if the item already
// finished) the given attempt. It accepts trailing publications of an
// attempt, such as transcript lines, but never those of an older attempt.
func (q *Queue) CheckAttempt(ctx context.Context, workItemID, runnerID string, attempt int) error {
	item, err := q.store.Get(ctx, workItemID)
	if err != nil {
		return err
	}
	if attempt != item.AttemptCount || (item.Status == ItemLeased && item.RunnerID != runnerID) {
		return ErrLeaseNotHeld
	}
	return nil
}

func checkLease(item *WorkItem, runnerID string, attempt int, now time.Time) error {
	if item.Status != ItemLeased || item.RunnerID != runnerID {
		return ErrLeaseNotHeld
	}
	if attempt != 0 && attempt != item.AttemptCount {
		return ErrLeaseNotHeld
	}
	if !now.Before(item.LeaseExpiresAt) {
		return ErrLeaseExpired
	}
	return nil
}

func leaseOf(item WorkItem) *Lease {
	return &Lease{
		WorkItemID:     item.ID,
		RunnerID:       item.RunnerID,
		Kind:           item.Kind,
		ExpiresAt:      item.LeaseExpiresAt,
		InputGitCommit: item.InputGitCommit,
		Attempt:        item.AttemptCount,
		Payload:        item.Payload,

		CancelRequested: item.CancelRequested,
	}
}
