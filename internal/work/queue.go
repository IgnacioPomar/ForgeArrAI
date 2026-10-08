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
	ErrNotImplemented = errors.New("work: not implemented")
	ErrNoWork         = errors.New("work: no work available")
	ErrNotFound       = errors.New("work: work item not found")
	ErrLeaseExpired   = errors.New("work: lease expired")
	ErrLeaseNotHeld   = errors.New("work: lease held by another runner")
	ErrInputMismatch  = errors.New("work: input commit does not match the lease")
	ErrInvalidResult  = errors.New("work: result does not match the output schema")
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
}

type Lease struct {
	WorkItemID     string
	RunnerID       string
	Kind           string
	ExpiresAt      time.Time
	InputGitCommit string
	Attempt        int
}

type ResultSubmission struct {
	WorkItemID     string
	RunnerID       string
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
	ErrorKind  string
	Retryable  bool
}

type Queue struct {
	store    Store
	clock    func() time.Time
	leaseTTL time.Duration
}

func New(store Store, clock func() time.Time, leaseTTL time.Duration) *Queue {
	return &Queue{store: store, clock: clock, leaseTTL: leaseTTL}
}

// Claim leases the next available item (READY with available_at <= now, or
// LEASED with an expired lease) to runnerID and increments its attempt count.
// A lease is expired when now >= its expiry. A retryable failure makes the
// item available again immediately (no backoff yet).
func (q *Queue) Claim(ctx context.Context, runnerID string) (*Lease, error) {
	return nil, ErrNotImplemented
}

// Heartbeat renews an active lease held by runnerID.
func (q *Queue) Heartbeat(ctx context.Context, workItemID, runnerID string) (*Lease, error) {
	return nil, ErrNotImplemented
}

// Complete accepts a result. A repeated idempotency key for the same work item
// returns the original receipt, even after the lease ended. Otherwise the lease must be active and held by the runner, the
// input commit must match the lease and the output must match the schema.
func (q *Queue) Complete(ctx context.Context, sub ResultSubmission) (Receipt, error) {
	return Receipt{}, ErrNotImplemented
}

// Fail records a typed failure. Retryable failures below MaxAttempts return
// the item to READY; otherwise it becomes FAILED.
func (q *Queue) Fail(ctx context.Context, sub FailureSubmission) error {
	return ErrNotImplemented
}
