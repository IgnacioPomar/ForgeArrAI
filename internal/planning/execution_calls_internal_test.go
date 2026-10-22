package planning

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"dor/internal/work"
	"dor/pkg/contracts"
)

// A call its runner never closed is closed when the task ends, unless its
// work item can still report: waiting in the queue, or with a live lease (a
// step of an integration of the same task that is running). A finished item
// is never cancelled, whatever was asked of it afterwards.
func TestOrphanedCallEnd(t *testing.T) {
	now := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	live, expired := now.Add(time.Minute), now.Add(-time.Minute)
	for _, c := range []struct {
		name     string
		item     work.WorkItem
		orphaned bool
		status   string
		kind     string
	}{
		{"live lease is left running", work.WorkItem{Status: work.ItemLeased, LeaseExpiresAt: live}, false, "", ""},
		{"live lease being cancelled is left running", work.WorkItem{Status: work.ItemLeased, LeaseExpiresAt: live, CancelRequested: true}, false, "", ""},
		{"ready item is left running", work.WorkItem{Status: work.ItemReady}, false, "", ""},
		{"expired lease is lost", work.WorkItem{Status: work.ItemLeased, LeaseExpiresAt: expired}, true, contracts.RunFailed, errLeaseLost},
		{"expired lease cancelled by the user", work.WorkItem{Status: work.ItemLeased, LeaseExpiresAt: expired, CancelRequested: true}, true, contracts.RunCancelled, "cancelled"},
		{"failed item without cancel is lost", work.WorkItem{Status: work.ItemFailed}, true, contracts.RunFailed, errLeaseLost},
		{"failed item cancelled by the user", work.WorkItem{Status: work.ItemFailed, CancelRequested: true}, true, contracts.RunCancelled, "cancelled"},
		{"done item with a leftover call is lost", work.WorkItem{Status: work.ItemDone}, true, contracts.RunFailed, errLeaseLost},
		{"done item is not cancelled afterwards", work.WorkItem{Status: work.ItemDone, CancelRequested: true}, true, contracts.RunFailed, errLeaseLost},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, kind, orphaned := orphanedCallEnd(c.item, now)
			assert.Equal(t, c.orphaned, orphaned)
			assert.Equal(t, c.status, status)
			assert.Equal(t, c.kind, kind)
		})
	}
}
