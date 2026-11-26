package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/pkg/contracts"
)

// Views returns the stored view of every task, in a form the calibration
// report aggregates.
func TestExecutionStoreViews(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "test_" + hex.EncodeToString(b)
	pool, err := Open(ctx, url, schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		pool.Close()
	})
	require.NoError(t, Migrate(ctx, pool))

	now := time.Now().UTC().Truncate(time.Microsecond)
	view, err := json.Marshal(contracts.ExecutionView{ID: "T-1", Tasks: []contracts.ExecutionTaskView{{
		ID: "a", Status: contracts.TaskDone, Budget: &contracts.TaskBudgetView{SpentUSD: 2},
		Selection: &contracts.SelectionSnapshot{TaskSelection: contracts.TaskSelection{PolicyVersion: 1, Model: "m", Effort: "low", Band: &contracts.PolicyBand{Min: 0, Max: 2}}},
	}}})
	require.NoError(t, err)
	s := NewExecutionStore(pool)
	require.NoError(t, s.Save(ctx, circuit.Record{ID: "T-1", Req: json.RawMessage(`{}`), View: view, Attempts: json.RawMessage(`[]`), CreatedAt: now, UpdatedAt: now}))

	views, err := s.Views(ctx, contracts.CalibrationFilter{})
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.Equal(t, "T-1", views[0].ID)
	require.Len(t, views[0].Tasks, 1)
	assert.Equal(t, 1, views[0].Tasks[0].Selection.PolicyVersion)
	assert.InDelta(t, 2, views[0].Tasks[0].Budget.SpentUSD, 1e-9)
}

func TestExecutionStoreViewsFilter(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "test_" + hex.EncodeToString(b)
	pool, err := Open(ctx, url, schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		pool.Close()
	})
	require.NoError(t, Migrate(ctx, pool))
	now := time.Now().UTC().Truncate(time.Microsecond)
	s := NewExecutionStore(pool)
	require.NoError(t, s.Save(ctx, circuit.Record{ID: "T-1", StoryID: "I-1", Req: json.RawMessage(`{}`), View: json.RawMessage(`{"id":"T-1"}`), Attempts: json.RawMessage(`[]`), CreatedAt: now, UpdatedAt: now}))

	views, err := s.Views(ctx, contracts.CalibrationFilter{StoryID: "I-1"})
	require.NoError(t, err)
	assert.Len(t, views, 1)
	views, err = s.Views(ctx, contracts.CalibrationFilter{StoryID: "other"})
	require.NoError(t, err)
	assert.Empty(t, views)
	views, err = s.Views(ctx, contracts.CalibrationFilter{Since: now.Add(-time.Hour)})
	require.NoError(t, err)
	assert.Len(t, views, 1)
	views, err = s.Views(ctx, contracts.CalibrationFilter{Since: now.Add(time.Hour)})
	require.NoError(t, err)
	assert.Empty(t, views)
}

// A view stored with the old name of the task list ("units") is read by the
// calibration query like one stored with the new one.
func TestExecutionStoreViewsReadsTheOldKey(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "test_" + hex.EncodeToString(b)
	pool, err := Open(ctx, url, schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		pool.Close()
	})
	require.NoError(t, Migrate(ctx, pool))

	now := time.Now().UTC().Truncate(time.Microsecond)
	s := NewExecutionStore(pool)
	old := `{"id": "T-old", "idea_id": "I-1", "current_unit": 0, "units": [{"id": "a", "title": "Old", "status": "DONE", "round": 0, "unit_branch": "agent_1"}]}`
	require.NoError(t, s.Save(ctx, circuit.Record{ID: "T-old", StoryID: "", Req: json.RawMessage(`{}`), View: json.RawMessage(old), Attempts: json.RawMessage(`[]`), CreatedAt: now, UpdatedAt: now}))
	cur, err := json.Marshal(contracts.ExecutionView{ID: "T-new", Tasks: []contracts.ExecutionTaskView{{ID: "b", Title: "New", Status: contracts.TaskDone}}})
	require.NoError(t, err)
	require.NoError(t, s.Save(ctx, circuit.Record{ID: "T-new", Req: json.RawMessage(`{}`), View: cur, Attempts: json.RawMessage(`[]`), CreatedAt: now.Add(time.Second), UpdatedAt: now}))

	views, err := s.Views(ctx, contracts.CalibrationFilter{})
	require.NoError(t, err)
	require.Len(t, views, 2)
	assert.Equal(t, "T-old", views[0].ID)
	require.Len(t, views[0].Tasks, 1)
	assert.Equal(t, "Old", views[0].Tasks[0].Title)
	assert.Equal(t, "agent_1", views[0].Tasks[0].TaskBranch)
	require.Len(t, views[1].Tasks, 1)
	assert.Equal(t, "New", views[1].Tasks[0].Title)
}
