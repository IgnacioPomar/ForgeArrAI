package work

import (
	"context"
	"time"
)

// Store persists work items and results. Each method is atomic.
type Store interface {
	// Insert adds a new item; ErrDuplicate if the id exists.
	Insert(ctx context.Context, item WorkItem) error
	// ClaimNext leases the oldest claimable item to runnerID until leaseUntil
	// and returns it. Items whose lease expired with no attempts left become
	// FAILED instead of being leased again. It returns ErrNoWork when nothing
	// is claimable at now. Items with a capability are only claimable when
	// caps is nil or contains it.
	ClaimNext(ctx context.Context, runnerID string, caps []string, now, leaseUntil time.Time) (WorkItem, error)
	Get(ctx context.Context, id string) (WorkItem, error)
	// Update applies fn to the item under a row lock; fn's error aborts it.
	Update(ctx context.Context, id string, fn func(*WorkItem) error) error
	// CompleteItem atomically replays the receipt stored for (workItemID,
	// idempotencyKey) if there is one; otherwise it applies check to the item
	// under a row lock and, if check succeeds, stores a new result version and
	// marks the item DONE.
	CompleteItem(ctx context.Context, workItemID, idempotencyKey string, output []byte, check func(*WorkItem) error) (Receipt, error)
}
