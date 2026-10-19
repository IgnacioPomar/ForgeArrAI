package legacycleanup

import (
	"context"
	"time"
)

// Rows and the two methods let the tests check the check after the cleanup.
type Rows = rows

func (c *Cleaner) Snapshot(ctx context.Context) (Rows, error) { return c.snapshot(ctx) }

func (c *Cleaner) CheckAfter(ctx context.Context, legacy []string, cutoff time.Time, before Rows) error {
	return c.checkAfter(ctx, legacy, cutoff, before)
}
