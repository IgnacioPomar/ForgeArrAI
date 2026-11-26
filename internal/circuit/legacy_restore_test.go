package circuit_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/pkg/contracts"
)

// A schema 4 definition as it was published, with the old names.
const legacyFlowV4 = `{
  "schema_version": 4,
  "policy": "untested",
  "checks": {},
  "gates": {"publish_unit": {"check_types": [], "skip_if_tree_tested": true}, "finalize_idea": {"check_types": []}},
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "publish", "kind": "publish_unit", "after": ["implement"]}
  ],
  "final": [{"id": "finalize", "kind": "finalize_idea"}]
}`

// A task stored with the old names (units, idea_*, idea_branch_v1, the
// "unit" stage, publish_unit) is restored with the new ones, and what the
// circuit saves afterwards has only the new ones.
func TestRestoreReadsATaskStoredWithTheOldNames(t *testing.T) {
	ctx := context.Background()
	def, err := json.Marshal(json.RawMessage(legacyFlowV4))
	require.NoError(t, err)
	req := `{"repo_path": "/repo", "spec": "plan", "idea_id": "I-1", "lifecycle": "idea_branch_v1", "idea_branch_id": "IB-1", "idea_expected_base": "b0",
	  "units": [{"id": "U1", "title": "First", "spec": "do it"}],
	  "flow": {"flow_id": "F-1", "name": "dev", "version": 1, "definition": ` + string(def) + `,
	    "prompts": [{"ref": "implementer@1", "sha256": "aa", "content": "Implement {{unit.title}}. {{previous_units}}"}]}}`
	view := `{"id": "T-old", "idea_id": "I-1", "status": "WAITING_HUMAN", "repo_path": "/repo", "branch": "forge/x", "base_ref": "main", "round": 0,
	  "max_corrections": 3, "lifecycle": "idea_branch_v1", "idea_branch_id": "IB-1", "idea_tip_sha": "t1",
	  "units": [{"id": "U1", "title": "First", "status": "PENDING", "round": 0, "unit_branch": "agent_1"}], "current_unit": 0,
	  "flow": {"flow_id": "F-1", "stage": "unit", "has_tests": false, "steps": [
	    {"id": "implement", "stage": "unit", "kind": "agent", "status": "PENDING", "runs": 0},
	    {"id": "publish", "stage": "unit", "kind": "publish_unit", "status": "PENDING", "runs": 0}]},
	  "pause": {"reason": "questions", "stage": "unit", "step_id": "implement", "unit": "U1", "message": "?"},
	  "created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	  "executions": [{"work_item_id": "W1", "step_id": "implement", "unit": "U1", "kind": "agent", "round": 0, "status": "done", "attempt": 1, "created_at": "2026-01-01T00:00:00Z"}]}`
	attempts := `[{"item_id": "W1", "step_id": "implement", "unit": "U1", "kind": "agent", "round": 0, "target_commit": "c0", "outcome": "ok", "error_kind": "", "message": "", "gate": "publish_unit", "created_at": "2026-01-01T00:00:00Z"}]`

	store := circuit.NewMemStore()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.Save(ctx, circuit.Record{ID: "T-old", StoryID: "I-1", Req: json.RawMessage(req), View: json.RawMessage(view),
		Attempts: json.RawMessage(attempts), CreatedAt: now, UpdatedAt: now}))

	c, _ := setup(t)
	require.NoError(t, c.Restore(ctx, store))
	got, err := c.Get(ctx, "T-old")
	require.NoError(t, err)
	assert.Equal(t, contracts.LifecycleStoryBranchV1, got.Lifecycle)
	assert.Equal(t, "I-1", got.StoryID)
	assert.Equal(t, "IB-1", got.StoryBranchID)
	assert.Equal(t, "t1", got.StoryTipSHA)
	require.Len(t, got.Tasks, 1)
	assert.Equal(t, "agent_1", got.Tasks[0].TaskBranch)
	require.NotNil(t, got.Pause)
	assert.Equal(t, "U1", got.Pause.Task)
	assert.Equal(t, contracts.StageTask, got.Pause.Stage)
	require.NotNil(t, got.Flow)
	assert.Equal(t, contracts.StageTask, got.Flow.Stage)
	require.GreaterOrEqual(t, len(got.Flow.Steps), 2)
	assert.Equal(t, contracts.StepKindPublishTask, got.Flow.Steps[1].Kind)

	// Saved again, the task has the new names only.
	recs, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, recs, 1)
	saved, err := json.Marshal(got)
	require.NoError(t, err)
	for _, old := range []string{`"idea_`, `"units"`, `"current_unit"`, `"unit":`, `"unit_branch"`, `"executions":`, `idea_branch_v1`, `"publish_unit"`} {
		assert.NotContains(t, string(saved), old)
	}
}
