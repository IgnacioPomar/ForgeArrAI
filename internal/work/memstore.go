package work

import (
	"context"
	"sync"
	"time"
)

// MemStore is an in-memory Store for tests and single-process development.
type MemStore struct {
	mu      sync.Mutex
	items   map[string]*WorkItem
	order   []string
	results map[string]Receipt // keyed by work item id + idempotency key
	counts  map[string]int
}

func NewMemStore(items ...WorkItem) *MemStore {
	s := &MemStore{items: map[string]*WorkItem{}, results: map[string]Receipt{}, counts: map[string]int{}}
	for _, item := range items {
		s.items[item.ID] = &item
		s.order = append(s.order, item.ID)
	}
	return s
}

// ResultVersions returns how many result versions were stored for an item.
func (s *MemStore) ResultVersions(workItemID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[workItemID]
}

func (s *MemStore) ClaimNext(ctx context.Context, runnerID string, now, leaseUntil time.Time) (WorkItem, error) {
	return WorkItem{}, ErrNotImplemented
}

func (s *MemStore) Get(ctx context.Context, id string) (WorkItem, error) {
	return WorkItem{}, ErrNotImplemented
}

func (s *MemStore) Update(ctx context.Context, id string, fn func(*WorkItem) error) error {
	return ErrNotImplemented
}

func (s *MemStore) CompleteItem(ctx context.Context, workItemID, idempotencyKey string, output []byte, check func(*WorkItem) error) (Receipt, error) {
	return Receipt{}, ErrNotImplemented
}
