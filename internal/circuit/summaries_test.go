package circuit

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"dor/pkg/contracts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// summaryExecution is an execution whose leaves have done the given summaries;
// parents[i] is the task leaf i is a subtask of ("" for a task on its own).
func summaryExecution(t *testing.T, current int, summaries, parents []string) *execution {
	e := &execution{}
	for i, s := range summaries {
		h, err := json.Marshal(map[string]string{"summary": s})
		require.NoError(t, err)
		id := fmt.Sprintf("t%d", i)
		e.req.Tasks = append(e.req.Tasks, contracts.ExecutionTask{ID: id, Title: id, ParentTaskID: parents[i]})
		e.view.Tasks = append(e.view.Tasks, contracts.ExecutionTaskView{ID: id, Title: id, Commit: "c" + id, Handoff: h})
	}
	e.view.CurrentTask = current
	return e
}

func TestPreviousTasksKeepsTheWholeSummary(t *testing.T) {
	SetSummaryBudget(0)
	long := "Built the parser.\nSecond line with the new contract.\n" + strings.Repeat("x", 500)
	e := summaryExecution(t, 1, []string{long, "next"}, []string{"", ""})
	got := previousTasks(e, 1)
	require.Len(t, got, 1)
	assert.Equal(t, strings.TrimSpace(long), got[0].Summary)
}

func TestPreviousTasksCompactsTheOldestOverBudget(t *testing.T) {
	SetSummaryBudget(2000)
	t.Cleanup(func() { SetSummaryBudget(0) })
	body := func(s string) string { return s + " first. " + strings.Repeat("detail ", 100) }
	// leaves 0 and 1 are old tasks; 2 and 3 are the previous task and the
	// subtask of the current one done; 4 is the current leaf.
	e := summaryExecution(t, 4,
		[]string{body("old0"), body("old1"), body("prev"), body("cur"), "now"},
		[]string{"", "", "", "T", "T"})
	e.req.Tasks[3].ParentTaskID, e.req.Tasks[4].ParentTaskID = "T", "T"
	got := previousTasks(e, 4)
	require.Len(t, got, 4)
	assert.Equal(t, "old0 first.", got[0].Summary)
	assert.Equal(t, "old1 first.", got[1].Summary)
	assert.Contains(t, got[2].Summary, "detail detail")
	assert.Contains(t, got[3].Summary, "detail detail")
	assert.Equal(t, "ct0", got[0].Commit)
}

func TestPreviousTasksWithinBudgetAreNotCompacted(t *testing.T) {
	SetSummaryBudget(0)
	e := summaryExecution(t, 2, []string{"a. more", "b. more"}, []string{"", ""})
	got := previousTasks(e, 2)
	assert.Equal(t, "a. more", got[0].Summary)
}

func TestPreviousTasksNeverExceedTheBudget(t *testing.T) {
	SetSummaryBudget(2000)
	t.Cleanup(func() { SetSummaryBudget(0) })
	huge := strings.Repeat("word ", 1000)
	var sums, parents []string
	for i := 0; i < 30; i++ {
		sums, parents = append(sums, huge), append(parents, "")
	}
	e := summaryExecution(t, 30, append(sums, "now"), append(parents, ""))
	got := previousTasks(e, 30)
	size := 0
	for _, s := range got {
		size += summarySize(s)
	}
	assert.LessOrEqual(t, size, 2000)
	assert.NotEmpty(t, got)
	assert.Equal(t, "t29", got[len(got)-1].ID, "the most recent work is what stays")
}

func TestStoryOfFallsBackToTheHeadOfThePlan(t *testing.T) {
	assert.Equal(t, "Title\n\nGoal", storyOf(contracts.CreateExecutionRequest{StorySummary: " Title\n\nGoal ", Spec: "plan"}))
	plan := "# Plan\n\nThe goal.\n\n## Tasks\n\n" + strings.Repeat("detail\n", 500)
	assert.Equal(t, "# Plan\n\nThe goal.", storyOf(contracts.CreateExecutionRequest{Spec: plan}))
	long := storyOf(contracts.CreateExecutionRequest{Spec: strings.Repeat("a", 5000)})
	assert.LessOrEqual(t, len([]rune(long)), storyMax+1)
}
