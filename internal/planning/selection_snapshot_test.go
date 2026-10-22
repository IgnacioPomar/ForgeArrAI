package planning_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/pkg/contracts"
)

// The path the tour does not run through the server: a unit scored by the
// planner gets its scores corrected (PATCH …/scores), its exception approved
// (POST …/exception), the plan approved and executed. The task must pin the
// selection those steps left: the active version, the corrected points, the
// approved model and effort with the extra budget, and the approver.
func TestCorrectedScoresAndApprovedExceptionPinTheSnapshot(t *testing.T) {
	e := setupImpl(t)
	// The runner announces the models of the exception and of its band.
	e.svc.RunnerSeen(e.ctx, "runner-1", append(append([]string{}, implementCaps...),
		"implement:claude/claude-opus-5-5", "implement:claude/claude-sonnet-5-5"), nil)

	u := planning.ScoredTask("hard", 1, 1, 0, 0, "R0")
	u.Assessment.ExceptionRequest = &contracts.ExceptionRequest{Model: "claude-opus-5-5", Effort: "xhigh", Problem: "p",
		WhyHighInsufficient: "w", ExpectedResult: "r", ExtraBudgetUSD: 4}
	story := e.planWithTasks([]contracts.PlanTask{u})

	// The planner's points (2) give haiku; the exception waits for a person.
	pending := e.selections(story.ID, 1)[0].Selection
	require.Equal(t, contracts.SelectionExceptionPending, pending.Status)
	require.Equal(t, "claude-haiku-5-5", pending.Model)

	// The correction is 4 points: sonnet at medium with $3, and the exception
	// is still pending.
	corrected, err := e.editScores(story.ID, "hard", "toca tres módulos",
		contracts.ScoreChange{Factor: contracts.FactorUncertainty, Points: 1},
		contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 1},
		contracts.ScoreChange{Factor: contracts.FactorCoordination, Points: 1},
		contracts.ScoreChange{Factor: contracts.FactorVerification, Points: 1})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionExceptionPending, corrected.Selection.Status)
	assert.Equal(t, 4, corrected.Selection.Total)
	assert.Equal(t, "claude-sonnet-5-5", corrected.Selection.Model)
	assert.Len(t, corrected.Selection.Edits, 2, "only the factors that changed are audited")

	// The approval uses the requested model and effort, and adds the extra
	// budget to the band's $3.
	approved, err := e.svc.DecideTaskException(e.ctx, story.ID, 1, "hard", contracts.DecideTaskExceptionRequest{Approved: true, Reason: "vale", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, approved.Selection.Status)
	assert.Equal(t, "claude-opus-5-5", approved.Selection.Model)
	assert.Equal(t, "xhigh", approved.Selection.Effort)
	assert.Equal(t, 7.0, approved.Selection.Budget.MaxCostUSD)
	evs := e.selectionEvents(story.ID, 1)
	require.Len(t, evs, 3, "the plan's assessment, the score edit and the decision")
	assert.Equal(t, "exception_decided", evs[2].Kind)
	assert.Equal(t, "bea", evs[2].Author)

	// Approving the plan and executing it pins the selection in the task.
	require.NoError(t, e.svc.Approve(e.ctx, story.ID, 1))
	execution := e.execute(story.ID)
	require.Len(t, execution.Tasks, 1)
	snap := execution.Tasks[0].Selection
	require.NotNil(t, snap, "the unit pins its selection")
	assert.Equal(t, 1, snap.PolicyVersion, "the active version")
	assert.Equal(t, 0, snap.AssessedPolicyVersion, "assessed with the active version")
	assert.Equal(t, contracts.SelectionReady, snap.Status)
	assert.Equal(t, 4, snap.Total)
	assert.Equal(t, "medium", snap.Complexity, "4 points derive the medium complexity")
	assert.Equal(t, "claude-opus-5-5", snap.Model)
	assert.Equal(t, "xhigh", snap.Effort)
	assert.Equal(t, 7.0, snap.Budget.MaxCostUSD)
	assert.True(t, snap.BudgetEnforce)
	assert.Equal(t, []float64{0.5, 0.8, 1.0}, snap.Thresholds)
	require.NotNil(t, snap.Exception)
	require.NotNil(t, snap.Exception.Decision)
	assert.Equal(t, "bea", snap.Exception.Decision.Approver)
	assert.Equal(t, "claude-opus-5-5", execution.Tasks[0].Model)
	assert.Equal(t, "xhigh", execution.Tasks[0].Effort)
}
