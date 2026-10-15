package work

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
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
	outputs map[string][][]byte // result versions per work item
}

func NewMemStore(items ...WorkItem) *MemStore {
	s := &MemStore{items: map[string]*WorkItem{}, results: map[string]Receipt{}, counts: map[string]int{}, outputs: map[string][][]byte{}}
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

// LatestOutput returns the newest result stored for an item.
func (s *MemStore) LatestOutput(_ context.Context, workItemID string) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	versions := s.outputs[workItemID]
	if len(versions) == 0 {
		return nil, ErrNotFound
	}
	return append(json.RawMessage(nil), versions[len(versions)-1]...), nil
}

func (s *MemStore) Insert(ctx context.Context, item WorkItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[item.ID]; ok {
		return ErrDuplicate
	}
	s.items[item.ID] = &item
	s.order = append(s.order, item.ID)
	return nil
}

func (s *MemStore) ClaimNext(ctx context.Context, runnerID string, caps []string, now, leaseUntil time.Time) (WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidates := make([]*WorkItem, 0, len(s.order))
	for _, id := range s.order {
		item := s.items[id]
		switch {
		case item.Status == ItemReady && !item.AvailableAt.After(now):
		case item.Status == ItemLeased && !now.Before(item.LeaseExpiresAt):
			if item.MaxAttempts > 0 && item.AttemptCount >= item.MaxAttempts {
				item.Status = ItemFailed
				item.RunnerID = ""
				continue
			}
		default:
			continue
		}
		if item.AffinityRunnerID != "" && item.AffinityRunnerID != runnerID {
			continue
		}
		if !HasCapability(caps, item.Capability) {
			continue
		}
		candidates = append(candidates, item)
	}
	if len(candidates) == 0 {
		return WorkItem{}, ErrNoWork
	}
	// Stable sort keeps insertion order between items available at once.
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].AvailableAt.Before(candidates[j].AvailableAt)
	})
	item := candidates[0]
	item.Status = ItemLeased
	item.RunnerID = runnerID
	item.LeaseExpiresAt = leaseUntil
	item.AttemptCount++
	return *item, nil
}

func (s *MemStore) Get(ctx context.Context, id string) (WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[id]
	if !ok {
		return WorkItem{}, ErrNotFound
	}
	return *item, nil
}

func (s *MemStore) Update(ctx context.Context, id string, fn func(*WorkItem) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[id]
	if !ok {
		return ErrNotFound
	}
	updated := *item
	if err := fn(&updated); err != nil {
		return err
	}
	*item = updated
	return nil
}

func (s *MemStore) CompleteItem(ctx context.Context, workItemID, idempotencyKey string, output []byte, check func(*WorkItem) error) (Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := workItemID + "\x00" + idempotencyKey
	if receipt, ok := s.results[key]; ok {
		receipt.Replayed = true
		return receipt, nil
	}
	item, ok := s.items[workItemID]
	if !ok {
		return Receipt{}, ErrNotFound
	}
	if err := check(item); err != nil {
		return Receipt{}, err
	}
	s.counts[workItemID]++
	s.outputs[workItemID] = append(s.outputs[workItemID], append([]byte(nil), output...))
	item.Status = ItemDone
	receipt := Receipt{WorkItemID: workItemID, ResultVersion: s.counts[workItemID]}
	s.results[key] = receipt
	return receipt, nil
}

// CapabilitySep joins the capabilities an item requires all at once.
const CapabilitySep = ","

// Capabilities is the capability of an item that requires every one of caps
// (duplicates and empty ones dropped).
func Capabilities(caps ...string) string {
	var out []string
	for _, c := range caps {
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return strings.Join(out, CapabilitySep)
}

// HasCapability reports whether a runner announcing caps may claim an item
// that requires capability (every one of them, when it lists several). nil
// caps (nothing announced) accepts any item.
func HasCapability(caps []string, capability string) bool {
	if capability == "" || caps == nil {
		return true
	}
	for _, c := range strings.Split(capability, CapabilitySep) {
		if !slices.Contains(caps, c) {
			return false
		}
	}
	return true
}
