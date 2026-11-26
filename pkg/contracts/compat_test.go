package contracts_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

// legacyKeyRE matches a JSON key that only the old vocabulary used.
var legacyKeyRE = regexp.MustCompile(`"(idea_[a-z_]+|units|unit|unit_[a-z_]+|[a-z]+_unit|executions)":`)

func readLegacy(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return data
}

// writtenWithNewNames re-encodes v and checks it has none of the old keys.
func writtenWithNewNames(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	require.NoError(t, err)
	assert.Empty(t, legacyKeyRE.FindAllString(string(out), -1), "old keys in %s", out)
	return out
}

func TestExecutionViewReadsTheOldNames(t *testing.T) {
	var v contracts.ExecutionView
	require.NoError(t, json.Unmarshal(readLegacy(t, "execution_view.legacy.json"), &v))
	assert.Equal(t, "I-1", v.StoryID)
	require.Len(t, v.Tasks, 2)
	assert.Equal(t, "agent_1", v.Tasks[0].TaskBranch)
	assert.Equal(t, 1, v.CurrentTask)
	assert.Equal(t, "IB-1", v.StoryBranchID)
	assert.Equal(t, "b1", v.StoryBaseSHA)
	assert.Equal(t, "t1", v.StoryTipSHA)
	assert.Equal(t, "tr1", v.StoryTipTree)
	require.NotNil(t, v.FinalTask)
	assert.Equal(t, "F", v.FinalTask.ID)
	require.NotNil(t, v.StoryIntegration)
	assert.Equal(t, "t1", v.StoryIntegration.StoryTip)
	assert.Equal(t, "tr1", v.StoryIntegration.StoryTree)
	require.Len(t, v.Replans, 1)
	assert.Equal(t, "U2", v.Replans[0].FromTask)
	assert.Equal(t, 2, v.Replans[0].Tasks)
	require.Len(t, v.Events, 1)
	assert.Equal(t, "U1", v.Events[0].Task)
	require.Len(t, v.Attempts, 1)
	assert.Equal(t, "U1", v.Attempts[0].Task)
	assert.Equal(t, "U2", v.Pause.Task)

	// The values are read with the current names.
	assert.Equal(t, contracts.LifecycleStoryBranchV1, v.Lifecycle)
	assert.Equal(t, contracts.StageTask, v.Pause.Stage)
	assert.Equal(t, contracts.StageTask, v.Flow.Stage)
	assert.Equal(t, contracts.StageTask, v.Flow.Steps[0].Stage)
	assert.Equal(t, contracts.StepKindPublishTask, v.Flow.Steps[1].Kind)
	assert.Equal(t, contracts.StepKindFinalizeStory, v.Flow.Steps[2].Kind)

	// Written again, the view has the new names only and reads back the same.
	var again contracts.ExecutionView
	require.NoError(t, json.Unmarshal(writtenWithNewNames(t, v), &again))
	assert.Equal(t, v, again)
}

func TestExecutionRequestReadsTheOldNames(t *testing.T) {
	var r contracts.CreateExecutionRequest
	require.NoError(t, contracts.DecodeStoredRequest(readLegacy(t, "execution_request.legacy.json"), &r))
	assert.Equal(t, "I-1", r.StoryID)
	assert.Equal(t, "e1", r.StoryExpectedBase)
	assert.Equal(t, "IB-1", r.StoryBranchID)
	assert.Equal(t, contracts.LifecycleStoryBranchV1, r.Lifecycle)
	require.Len(t, r.Tasks, 2)
	assert.Equal(t, "do it", r.Tasks[0].Spec)

	var again contracts.CreateExecutionRequest
	require.NoError(t, json.Unmarshal(writtenWithNewNames(t, r), &again))
	assert.Equal(t, r, again)
}

func TestMergeReportContentReadsTheOldNames(t *testing.T) {
	var c contracts.MergeReportContent
	require.NoError(t, json.Unmarshal(readLegacy(t, "merge_report_content.legacy.json"), &c))
	assert.Equal(t, "I-1", c.StoryID)
	assert.Equal(t, "T-1", c.ExecutionID, "task_id was the execution in the old documents")
	assert.Equal(t, "forge/x", c.StoryBranch)
	require.NotNil(t, c.Task)
	assert.Equal(t, "U1", c.Task.ID)
	assert.Equal(t, "t0", c.SHAs.StoryTipBefore)
	assert.Equal(t, "t1", c.SHAs.StoryTipAfter)

	var again contracts.MergeReportContent
	require.NoError(t, json.Unmarshal(writtenWithNewNames(t, c), &again))
	assert.Equal(t, c, again)
}

func TestPlanResultReadsUnitsAsTasks(t *testing.T) {
	var r contracts.PlanResult
	require.NoError(t, json.Unmarshal(readLegacy(t, "plan_result.legacy.json"), &r))
	require.Len(t, r.Tasks, 1)
	assert.Equal(t, "U1", r.Tasks[0].ID)
	writtenWithNewNames(t, r)
}

func TestStoryBranchLifecycleIsRecognizedWhateverTheName(t *testing.T) {
	assert.Equal(t, contracts.LifecycleStoryBranchV1, contracts.NormalizeLifecycle("idea_branch_v1"))
	assert.Equal(t, contracts.LifecycleStoryBranchV1, contracts.NormalizeLifecycle(contracts.LifecycleStoryBranchV1))
	assert.Equal(t, contracts.LifecycleLegacyIntegrate, contracts.NormalizeLifecycle(contracts.LifecycleLegacyIntegrate))
}
