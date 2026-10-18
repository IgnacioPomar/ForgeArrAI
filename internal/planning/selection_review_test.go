package planning_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/pkg/contracts"
)

func (e *env) editScores(ideaID, unit string, reason string, changes ...contracts.ScoreChange) (contracts.UnitSelectionView, error) {
	return e.svc.EditUnitScores(e.ctx, ideaID, 1, unit, contracts.EditUnitScoresRequest{Scores: changes, Reason: reason, Author: "ana"})
}

// Correcting scores recalculates the selection with the active policy, keeps
// the planner's assessment, mirrors the assignment in the unit of the plan
// (the copy execution reads) and audits author, reason and the change.
func TestEditUnitScoresRecalculates(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits([]contracts.PlanUnit{planning.ScoredUnit("a", 0, 1, 0, 0, "R0")})
	require.Equal(t, "claude-haiku-5-5", idea.Plans[0].Units[0].Model)

	v, err := e.editScores(idea.ID, "a", "toca tres módulos",
		contracts.ScoreChange{Factor: contracts.FactorUncertainty, Points: 2},
		contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 2},
		contracts.ScoreChange{Factor: contracts.FactorCoordination, Points: 2},
		contracts.ScoreChange{Factor: contracts.FactorVerification, Points: 1})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, 7, v.Selection.Total)
	assert.Equal(t, "claude-opus-5-5", v.Selection.Model)
	assert.Equal(t, "high", v.Selection.Effort)
	require.Len(t, v.Selection.Edits, 4)
	assert.Equal(t, contracts.ScoreEdit{Factor: contracts.FactorUncertainty, Points: 2, Reason: "toca tres módulos", Author: "ana"}, v.Selection.Edits[0])
	require.NotNil(t, v.Assessment)
	assert.Equal(t, 0, *v.Assessment.Scores.Uncertainty.Points, "the planner's assessment stays as delivered")

	unit := e.get(idea.ID).Plans[0].Units[0]
	assert.Equal(t, "claude-opus-5-5", unit.Model)
	assert.Equal(t, "high", unit.Effort)
	assert.Equal(t, "high", unit.Complexity)
	stored := e.selections(idea.ID, 1)[0]
	assert.Equal(t, 7, stored.Selection.Total)

	evs := e.selectionEvents(idea.ID, 1)
	require.Len(t, evs, 2)
	assert.Equal(t, "score_edited", evs[1].Kind)
	assert.Equal(t, "ana", evs[1].Author)
	assert.Equal(t, "toca tres módulos", evs[1].Reason)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(evs[1].Payload, &payload))
	assert.EqualValues(t, 1, payload["before"].(map[string]any)["total"])
	assert.EqualValues(t, 7, payload["after"].(map[string]any)["total"])
}

func TestEditUnitScoresScoresAnUnscoredUnit(t *testing.T) {
	e := setup(t)
	u := planning.ScoredUnit("a", 1, 1, 1, 1, "R1")
	u.Assessment.Scores.Coupling.Points = nil
	idea := e.planWithUnits([]contracts.PlanUnit{u})
	require.Equal(t, contracts.SelectionUnscored, e.selections(idea.ID, 1)[0].Selection.Status)

	v, err := e.editScores(idea.ID, "a", "acoplamiento medio", contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 1})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, 4, v.Selection.Total)
	assert.Equal(t, "claude-sonnet-5-5", v.Selection.Model)
}

func TestEditUnitScoresValidation(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits([]contracts.PlanUnit{planning.ScoredUnit("a", 0, 0, 0, 0, "R0")})
	ok := contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 1}
	for name, tc := range map[string]struct {
		req  contracts.EditUnitScoresRequest
		want error
	}{
		"no reason":       {contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{ok}, Author: "ana"}, planning.ErrInvalid},
		"no author":       {contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{ok}, Reason: "r"}, planning.ErrInvalid},
		"no scores":       {contracts.EditUnitScoresRequest{Reason: "r", Author: "ana"}, planning.ErrInvalid},
		"unknown factor":  {contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{{Factor: "x", Points: 1}}, Reason: "r", Author: "ana"}, planning.ErrInvalid},
		"out of range":    {contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{{Factor: contracts.FactorCoupling, Points: 3}}, Reason: "r", Author: "ana"}, planning.ErrInvalid},
		"repeated factor": {contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{ok, ok}, Reason: "r", Author: "ana"}, planning.ErrInvalid},
		"no change":       {contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{{Factor: contracts.FactorCoupling, Points: 0}}, Reason: "r", Author: "ana"}, planning.ErrConflict},
	} {
		_, err := e.svc.EditUnitScores(e.ctx, idea.ID, 1, "a", tc.req)
		assert.ErrorIs(t, err, tc.want, name)
	}
	_, err := e.svc.EditUnitScores(e.ctx, idea.ID, 1, "zzz", contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{ok}, Reason: "r", Author: "ana"})
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.svc.EditUnitScores(e.ctx, idea.ID, 2, "a", contracts.EditUnitScoresRequest{Scores: []contracts.ScoreChange{ok}, Reason: "r", Author: "ana"})
	assert.ErrorIs(t, err, planning.ErrConflict, "only the latest plan version")
	assert.Equal(t, 0, e.selections(idea.ID, 1)[0].Selection.Total)
	assert.Len(t, e.selectionEvents(idea.ID, 1), 1, "refused edits leave no audit")
}

func exceptionUnit(model, effort string) contracts.PlanUnit {
	u := planning.ScoredUnit("hard", 2, 2, 1, 1, "R2")
	u.Assessment.ExceptionRequest = &contracts.ExceptionRequest{Model: model, Effort: effort, Problem: "p", WhyHighInsufficient: "w", ExpectedResult: "r", ExtraBudgetUSD: 4}
	return u
}

// Approving an exception uses its model and effort and the extra budget;
// the decision is audited with the approver; editing the scores afterwards
// reopens the decision.
func TestDecideUnitExceptionApprove(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits([]contracts.PlanUnit{exceptionUnit("claude-opus-5-5", "xhigh")})
	require.Equal(t, "", idea.Plans[0].Units[0].Model)

	_, err := e.svc.DecideUnitException(e.ctx, idea.ID, 1, "hard", contracts.DecideUnitExceptionRequest{Approved: true})
	require.ErrorIs(t, err, planning.ErrInvalid, "the approver is required")

	v, err := e.svc.DecideUnitException(e.ctx, idea.ID, 1, "hard", contracts.DecideUnitExceptionRequest{Approved: true, Reason: "ok", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, "claude-opus-5-5", v.Selection.Model)
	assert.Equal(t, "xhigh", v.Selection.Effort)
	assert.Equal(t, &contracts.ExceptionDecision{Approved: true, Approver: "bea", Reason: "ok"}, v.Selection.Exception.Decision)
	unit := e.get(idea.ID).Plans[0].Units[0]
	assert.Equal(t, "claude-opus-5-5", unit.Model)
	assert.Equal(t, "xhigh", unit.Effort)
	evs := e.selectionEvents(idea.ID, 1)
	require.Len(t, evs, 2)
	assert.Equal(t, "exception_decided", evs[1].Kind)
	assert.Equal(t, "bea", evs[1].Author)

	_, err = e.svc.DecideUnitException(e.ctx, idea.ID, 1, "hard", contracts.DecideUnitExceptionRequest{Approved: false, Reason: "x", Author: "bea"})
	assert.ErrorIs(t, err, planning.ErrConflict, "already decided")

	v, err = e.editScores(idea.ID, "hard", "menos incertidumbre", contracts.ScoreChange{Factor: contracts.FactorUncertainty, Points: 0})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionExceptionPending, v.Selection.Status, "the decision is reopened")
	assert.Nil(t, v.Selection.Exception.Decision)
	assert.Equal(t, "", e.get(idea.ID).Plans[0].Units[0].Model)
}

func TestDecideUnitExceptionReject(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits([]contracts.PlanUnit{exceptionUnit("claude-opus-5-5", "")})
	_, err := e.svc.DecideUnitException(e.ctx, idea.ID, 1, "hard", contracts.DecideUnitExceptionRequest{Author: "bea"})
	require.ErrorIs(t, err, planning.ErrInvalid, "rejecting needs a reason")

	v, err := e.svc.DecideUnitException(e.ctx, idea.ID, 1, "hard", contracts.DecideUnitExceptionRequest{Reason: "alcanza con high", Author: "bea"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionExceptionRejected, v.Selection.Status)
	assert.Equal(t, "", e.get(idea.ID).Plans[0].Units[0].Model)
	err = e.svc.Approve(e.ctx, idea.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "hard (exception_rejected)")
}

// A model the server does not allow cannot be approved as an exception.
func TestDecideUnitExceptionRefusesModelNotAllowed(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits([]contracts.PlanUnit{exceptionUnit("claude-fable-5-1", "")})
	_, err := e.svc.DecideUnitException(e.ctx, idea.ID, 1, "hard", contracts.DecideUnitExceptionRequest{Approved: true, Author: "bea"})
	require.ErrorIs(t, err, planning.ErrInvalid)
	assert.Equal(t, contracts.SelectionExceptionPending, e.selections(idea.ID, 1)[0].Selection.Status)
}

func TestDecideUnitExceptionWithoutRequest(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits([]contracts.PlanUnit{planning.ScoredUnit("a", 0, 0, 0, 0, "R0")})
	_, err := e.svc.DecideUnitException(e.ctx, idea.ID, 1, "a", contracts.DecideUnitExceptionRequest{Approved: true, Author: "bea"})
	assert.ErrorIs(t, err, planning.ErrConflict)
}

// Once the plan is approved the selections are pinned.
func TestSelectionReviewRefusedAfterApproval(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits([]contracts.PlanUnit{planning.ScoredUnit("a", 0, 0, 0, 0, "R0")})
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))
	_, err := e.editScores(idea.ID, "a", "r", contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 2})
	assert.ErrorIs(t, err, planning.ErrConflict)
}

func TestLatestUnitSelections(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits(planning.ScoredUnits("a", "b"))
	resp, err := e.svc.LatestUnitSelections(e.ctx, idea.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, resp.PlanVersion)
	assert.Len(t, resp.Units, 2)
	_, err = e.svc.PlanUnitSelections(e.ctx, idea.ID, 9)
	assert.ErrorIs(t, err, planning.ErrNotFound)
	_, err = e.svc.LatestUnitSelections(e.ctx, "nope")
	assert.ErrorIs(t, err, planning.ErrNotFound)
	empty := e.idea(3)
	resp, err = e.svc.LatestUnitSelections(e.ctx, empty.ID)
	require.NoError(t, err)
	assert.Empty(t, resp.Units)
}

// A plan that predates the policy has no selection rows: they are shown as
// unscored, and the first edit creates them (clearing the model of the old
// plan) and marks the plan as assessed with the active policy, so that it
// can be scored unit by unit and approved.
func TestEditUnitScoresOfAPlanThatPredatesThePolicy(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits(planning.ScoredUnits("a", "b"))
	e.legacyPlan(idea.ID, []contracts.PlanUnit{
		{ID: "a", Title: "A", Model: "claude-opus-5-5", Effort: "high"},
		{ID: "b", Title: "B", Model: "claude-haiku-5-5", Effort: "low"},
	})
	resp, err := e.svc.LatestUnitSelections(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, resp.Units, 2)
	assert.Equal(t, contracts.SelectionUnscored, resp.Units[0].Selection.Status)
	assert.Equal(t, &contracts.ProposedSelection{Model: "claude-opus-5-5", Effort: "high"}, resp.Units[0].ProposedIgnored)
	assert.Empty(t, e.selections(idea.ID, 1), "reading stores nothing")

	all := []contracts.ScoreChange{
		{Factor: contracts.FactorUncertainty, Points: 1}, {Factor: contracts.FactorCoupling, Points: 0},
		{Factor: contracts.FactorCoordination, Points: 0}, {Factor: contracts.FactorVerification, Points: 0},
	}
	_, err = e.svc.EditUnitScores(e.ctx, idea.ID, 1, "a", contracts.EditUnitScoresRequest{Scores: all, Reason: "r", Author: "ana"})
	require.NoError(t, err)
	var invalid contracts.UnitSelectionView
	for _, v := range e.selections(idea.ID, 1) {
		if v.UnitID == "a" {
			invalid = v
		}
	}
	assert.Equal(t, contracts.SelectionInvalid, invalid.Selection.Status, "the old plan has no risk level yet")

	risk := &contracts.UnitRisk{Level: "R1", Reason: "local"}
	v, err := e.svc.EditUnitScores(e.ctx, idea.ID, 1, "a", contracts.EditUnitScoresRequest{Risk: risk, Reason: "riesgo bajo", Author: "ana"})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, "claude-haiku-5-5", v.Selection.Model)
	assert.Equal(t, 1, v.Selection.PolicyVersion)

	units := e.get(idea.ID).Plans[0].Units
	assert.Equal(t, "claude-haiku-5-5", units[0].Model)
	assert.Equal(t, "", units[1].Model, "the model of the old plan is not kept")
	err = e.svc.Approve(e.ctx, idea.ID, 1)
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "b (unscored)")

	_, err = e.svc.EditUnitScores(e.ctx, idea.ID, 1, "b", contracts.EditUnitScoresRequest{Scores: all, Risk: risk, Reason: "r", Author: "ana"})
	require.NoError(t, err)
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))

	_, err = e.svc.EditUnitScores(e.ctx, "nope", 1, "a", contracts.EditUnitScoresRequest{Scores: all, Reason: "r", Author: "ana"})
	assert.ErrorIs(t, err, planning.ErrNotFound)
}

func TestEditUnitScoresOfAnUnknownUnitInALegacyPlanStoresNothing(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits(planning.ScoredUnits("a"))
	e.legacyPlan(idea.ID, []contracts.PlanUnit{{ID: "a", Title: "A"}})
	_, err := e.svc.EditUnitScores(e.ctx, idea.ID, 1, "zzz", contracts.EditUnitScoresRequest{
		Scores: []contracts.ScoreChange{{Factor: contracts.FactorCoupling, Points: 1}}, Reason: "r", Author: "ana"})
	require.ErrorIs(t, err, planning.ErrNotFound)
	assert.Empty(t, e.selections(idea.ID, 1))
}

// The whole path before the execution works with the active policy
// version, the one the plan will run with: after a later version is
// published, the view shows every unit selected with it (with the version
// it was assessed with), and an edit recalculates and stores the selection
// with it.
func TestEditUnitScoresUsesTheActivePolicyVersion(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits(planning.ScoredUnits("a", "b"))
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	for _, s := range e.selections(idea.ID, 1) {
		assert.Equal(t, 2, s.Selection.PolicyVersion, s.UnitID)
		assert.Equal(t, 1, s.AssessedPolicyVersion, s.UnitID)
	}

	v, err := e.editScores(idea.ID, "a", "r", contracts.ScoreChange{Factor: contracts.FactorCoupling, Points: 1})
	require.NoError(t, err)
	assert.Equal(t, 2, v.Selection.PolicyVersion)
	assert.Zero(t, v.AssessedPolicyVersion)
	sels := e.selections(idea.ID, 1)
	assert.Equal(t, 2, sels[0].Selection.PolicyVersion)
	assert.Zero(t, sels[0].AssessedPolicyVersion, "stored with the active version")
	assert.Equal(t, 2, sels[1].Selection.PolicyVersion)
	assert.Equal(t, 1, sels[1].AssessedPolicyVersion)
}

// With legacy: run_as_planned the units of a plan that predates the policy
// are shown as legacy with the planned model (xhigh becomes high); scoring
// one of them hands only that unit to the policy and keeps the others
// running as planned.
func TestEditUnitScoresOfALegacyPlanRunAsPlanned(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits(planning.ScoredUnits("a", "b"))
	e.legacyPlan(idea.ID, []contracts.PlanUnit{
		{ID: "a", Title: "A", Model: "claude-opus-5-5", Effort: "high"},
		{ID: "b", Title: "B", Model: "claude-haiku-5-5", Effort: "xhigh"},
	})
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)

	resp, err := e.svc.LatestUnitSelections(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, resp.Units, 2)
	for _, u := range resp.Units {
		assert.Equal(t, contracts.SelectionLegacy, u.Selection.Status, u.UnitID)
	}
	assert.Equal(t, "high", resp.Units[1].Selection.Effort)

	v, err := e.svc.EditUnitScores(e.ctx, idea.ID, 1, "a", contracts.EditUnitScoresRequest{
		Scores: []contracts.ScoreChange{
			{Factor: contracts.FactorUncertainty, Points: 0}, {Factor: contracts.FactorCoupling, Points: 1},
			{Factor: contracts.FactorCoordination, Points: 0}, {Factor: contracts.FactorVerification, Points: 0},
		},
		Risk: &contracts.UnitRisk{Level: "R0", Reason: "local"}, Reason: "r", Author: "ana",
	})
	require.NoError(t, err)
	assert.Equal(t, contracts.SelectionReady, v.Selection.Status)
	assert.Equal(t, 2, v.Selection.PolicyVersion)

	sels := e.selections(idea.ID, 1)
	require.Len(t, sels, 2)
	assert.Equal(t, contracts.SelectionLegacy, sels[1].Selection.Status)
	units := e.get(idea.ID).Plans[0].Units
	assert.Equal(t, "claude-haiku-5-5", units[1].Model, "the other unit keeps its planned model")
	assert.Equal(t, "high", units[1].Effort)
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))
}

func TestEditUnitScoresBoundsTheRiskText(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits(planning.ScoredUnits("a"))
	_, err := e.svc.EditUnitScores(e.ctx, idea.ID, 1, "a", contracts.EditUnitScoresRequest{
		Risk: &contracts.UnitRisk{Level: "R1", Reason: strings.Repeat("x", 2001)}, Reason: "r", Author: "ana"})
	assert.ErrorIs(t, err, planning.ErrInvalid)
	v, err := e.svc.EditUnitScores(e.ctx, idea.ID, 1, "a", contracts.EditUnitScoresRequest{
		Risk: &contracts.UnitRisk{Level: " R1 ", Reason: " local ", Environment: "  dev "}, Reason: "r", Author: "ana"})
	require.NoError(t, err)
	assert.Equal(t, contracts.UnitRisk{Level: "R1", Reason: "local", Environment: "dev"}, v.Selection.Risk)
}

func TestDecideUnitExceptionOfALegacyPlanIsAConflict(t *testing.T) {
	e := setup(t)
	idea := e.planWithUnits(planning.ScoredUnits("a"))
	e.legacyPlan(idea.ID, []contracts.PlanUnit{{ID: "a", Title: "A"}})
	_, err := e.svc.DecideUnitException(e.ctx, idea.ID, 1, "a", contracts.DecideUnitExceptionRequest{Approved: true, Author: "bea"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "score the unit first")
}

// Under run_as_planned a unit of an old plan without a model, or with one the
// server does not allow (Fable), stays legacy with no model, as it would run
// before being stored: it falls back to the model of the execution, never
// Fable, also once another unit of the plan was scored.
func TestLegacyRunAsPlannedUnitsWithoutModel(t *testing.T) {
	e := setupImpl(t, "claude-opus-5-5", "claude-fable-5-1", "claude-haiku-5-5")
	e.publishLegacyMode(contracts.LegacyRunAsPlanned)
	idea := e.planWithUnits(planning.ScoredUnits("a", "b", "c"))
	e.legacyPlan(idea.ID, []contracts.PlanUnit{
		{ID: "a", Title: "A", Effort: "low"},
		{ID: "b", Title: "B", Model: "claude-fable-5-1", Effort: "high"},
		{ID: "c", Title: "C", Model: "claude-haiku-5-5", Effort: "low"},
	})
	resp, err := e.svc.LatestUnitSelections(e.ctx, idea.ID)
	require.NoError(t, err)
	require.Len(t, resp.Units, 3)
	for _, u := range resp.Units {
		assert.Equal(t, contracts.SelectionLegacy, u.Selection.Status, u.UnitID)
	}
	assert.Equal(t, "", resp.Units[0].Selection.Model)
	assert.Equal(t, "", resp.Units[1].Selection.Model, "Fable is dropped")
	assert.Equal(t, &contracts.ProposedSelection{Model: "claude-fable-5-1", Effort: "high"}, resp.Units[1].ProposedIgnored, "the dropped model is kept as ignored")
	assert.Nil(t, resp.Units[2].ProposedIgnored, "nothing was changed")

	_, err = e.svc.EditUnitScores(e.ctx, idea.ID, 1, "c", contracts.EditUnitScoresRequest{
		Scores: []contracts.ScoreChange{
			{Factor: contracts.FactorUncertainty, Points: 0}, {Factor: contracts.FactorCoupling, Points: 0},
			{Factor: contracts.FactorCoordination, Points: 0}, {Factor: contracts.FactorVerification, Points: 0},
		},
		Risk: &contracts.UnitRisk{Level: "R0", Reason: "local"}, Reason: "r", Author: "ana"})
	require.NoError(t, err)
	for _, u := range e.selections(idea.ID, 1)[:2] {
		assert.Equal(t, contracts.SelectionLegacy, u.Selection.Status, u.UnitID)
	}
	require.NoError(t, e.svc.Approve(e.ctx, idea.ID, 1))

	_, err = e.svc.Execute(e.ctx, idea.ID, contracts.ExecuteRequest{Model: "claude-fable-5-1"})
	require.ErrorIs(t, err, planning.ErrConflict)
	assert.Contains(t, err.Error(), "only allowed as an approved exception")

	task := e.execute(idea.ID)
	require.Len(t, task.Units, 3)
	for _, u := range task.Units {
		assert.NotEqual(t, "claude-fable-5-1", u.Model, u.ID)
		assert.NotEmpty(t, u.Model, u.ID)
	}
}
