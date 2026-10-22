package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"dor/internal/circuit"
	"dor/internal/policy"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// maxCorrectionText bounds the title and the spec of a correction unit.
const maxCorrectionText = 20000

// What a correction runs with when the person who creates it chooses neither
// model nor effort.
const (
	defaultCorrectionModel  = "claude-sonnet-5-5"
	defaultCorrectionEffort = "medium"
)

// legacyCorrectionBudget is the budget of a correction when no selection
// policy is published; it is enforced all the same.
var legacyCorrectionBudget = contracts.UnitBudget{MaxCostUSD: 5, MaxMinutes: 60}

// CreateCorrection starts the correction of the idea whose integration
// integrationID failed (or went stale): a unit, with the title and spec the
// person reviewed, is appended to its finished task once the target branch
// has been merged into the branch of the idea (see circuit.AppendCorrectionUnit).
// The sync runs first and the task is not touched until it exists, so a
// merge in conflict only leaves its report. Only a failed or stale
// operation can be corrected; one that is ready must be cancelled first, so
// that nothing is cancelled behind the person's back. It returns the sync;
// the idea goes back to IMPLEMENTING when the task reopens (followCorrection).
//
// The person chooses the model and the effort of the unit: sonnet and medium
// when they choose none; Fable and an effort above high are refused, like for
// a task created through the API. The unit is pinned with a selection that
// carries the budget of a policy band (see correctionSelection), so that the
// correction is bound by limits like the units of a plan.
func (s *Service) CreateCorrection(ctx context.Context, ideaID, integrationID string, req contracts.CorrectionRequest) (contracts.TaskSync, error) {
	title, spec := strings.TrimSpace(redactSecrets(req.Title)), strings.TrimSpace(redactSecrets(req.Spec))
	switch {
	case s.tasks == nil:
		return contracts.TaskSync{}, conflictf("task execution is not enabled")
	case title == "" || strings.ContainsAny(title, "\r\n"):
		return contracts.TaskSync{}, invalidf("the title of the correction is one line that is not empty")
	case spec == "":
		return contracts.TaskSync{}, invalidf("the spec of the correction is empty")
	case len(title) > 300 || len(spec) > maxCorrectionText:
		return contracts.TaskSync{}, invalidf("the correction is too long")
	}
	q := s.q()
	op, err := q.GetIntegrationOperation(ctx, integrationID)
	if store.IsNoRows(err) || (err == nil && op.StoryID != ideaID) {
		return contracts.TaskSync{}, ErrNotFound
	}
	if err != nil {
		return contracts.TaskSync{}, err
	}
	switch op.Status {
	case contracts.IntegrationOpFailed, contracts.IntegrationOpStale:
	case contracts.IntegrationOpReady:
		return contracts.TaskSync{}, conflictf("the integration %s is ready to be published: cancel it before correcting the idea", op.ID)
	default:
		return contracts.TaskSync{}, conflictf("the integration %s is %s: only a failed or stale one is corrected", op.ID, op.Status)
	}
	idea, err := q.GetStory(ctx, ideaID)
	if err != nil {
		return contracts.TaskSync{}, err
	}
	if idea.Status != contracts.IdeaReadyToIntegrate {
		return contracts.TaskSync{}, conflictf("the idea is %s: only an idea ready to integrate is corrected", idea.Status)
	}
	branch, err := q.GetStoryBranch(ctx, op.StoryBranchID)
	if err != nil {
		return contracts.TaskSync{}, err
	}
	if cur, err := q.GetCurrentStoryBranch(ctx, ideaID); err != nil || cur.ID != branch.ID || branch.Status != contracts.IdeaBranchReady || branch.ExecutionID == "" {
		return contracts.TaskSync{}, conflictf("the branch %s of the idea is not ready to be corrected", branch.Name)
	}
	model, effort := orDefault(strings.TrimSpace(req.Model), defaultCorrectionModel), orDefault(strings.TrimSpace(req.Effort), defaultCorrectionEffort)
	switch {
	case model == policy.FableModel:
		return contracts.TaskSync{}, invalidf("model %s is only allowed as an approved exception of the selection policy", model)
	case !slices.Contains(legacyEfforts, effort):
		return contracts.TaskSync{}, invalidf("effort %q is not allowed for a correction (one of %s)", effort, strings.Join(legacyEfforts, ", "))
	}
	if err := s.checkModel(model); err != nil {
		return contracts.TaskSync{}, err
	}
	sel, err := correctionSelection(ctx, q, model, effort)
	if err != nil {
		return contracts.TaskSync{}, err
	}
	if err := s.checkRunnableAll(ctx, q, contracts.CapabilityImplement, []string{model}, contracts.RequiredCapabilities(sel)); err != nil {
		return contracts.TaskSync{}, err
	}
	view, err := s.tasks.Get(ctx, branch.ExecutionID)
	if err != nil {
		return contracts.TaskSync{}, integrationTaskError(err, branch.ExecutionID)
	}
	unit := contracts.TaskUnit{ID: nextCorrectionID(view.Units), Title: title, Spec: spec, Model: model, Effort: effort, Selection: sel}
	task, err := s.tasks.AppendCorrectionUnit(ctx, branch.ExecutionID, circuit.CorrectionRequest{
		SyncOperation: newID("SY"), Integration: op.ID, Target: branch.Target, Unit: unit})
	if err != nil {
		return contracts.TaskSync{}, integrationTaskError(err, branch.ExecutionID)
	}
	if task.Sync == nil {
		return contracts.TaskSync{}, fmt.Errorf("the correction of task %s left no sync", branch.ExecutionID)
	}
	return *task.Sync, nil
}

// correctionSelection is the selection a correction unit is pinned with. With
// a published policy it is a ready one with the model and the effort the
// person chose and the budget of the band for them: the band with the same
// model and effort, else the sonnet/medium one, else the one with the largest
// budget for the model; a model without any band is refused. The risk is R1
// and the delegation the policy's. Without a policy the unit is legacy, with
// a fixed budget the circuit enforces all the same.
func correctionSelection(ctx context.Context, q *db.Queries, model, effort string) (*contracts.SelectionSnapshot, error) {
	pol, version, ok, err := activePolicy(ctx, q)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &contracts.SelectionSnapshot{
			UnitSelection: contracts.UnitSelection{Model: model, Effort: effort, Budget: legacyCorrectionBudget, Status: contracts.SelectionLegacy},
			BudgetEnforce: true,
			Legacy:        true,
		}, nil
	}
	band, ok := correctionBand(pol.Bands, model, effort)
	if !ok {
		return nil, conflictf("the selection policy v%d has no band for %s: choose another model", version, model)
	}
	return PinSelection(contracts.UnitSelection{
		PolicyVersion: version, Total: band.Min, Band: &band, Model: model, Effort: effort, Budget: band.Budget, Delegation: pol.Delegation,
		Risk:           contracts.UnitRisk{Level: "R1", Reason: "unidad de corrección"},
		RequiredChecks: slices.Clone(pol.Risk["R1"].RequiredChecks), Status: contracts.SelectionReady,
	}, pol, 0, nil), nil
}

// correctionBand is the band whose budget bounds a correction on model and
// effort (see correctionSelection); false when the model has none.
func correctionBand(bands []contracts.PolicyBand, model, effort string) (contracts.PolicyBand, bool) {
	for _, want := range [][2]string{{model, effort}, {defaultCorrectionModel, defaultCorrectionEffort}} {
		if i := slices.IndexFunc(bands, func(b contracts.PolicyBand) bool { return b.Model == want[0] && b.Effort == want[1] }); i >= 0 {
			return bands[i], true
		}
	}
	var best contracts.PolicyBand
	found := false
	for _, b := range bands {
		if b.Model != model {
			continue
		}
		if !found || b.Budget.MaxCostUSD > best.Budget.MaxCostUSD ||
			(b.Budget.MaxCostUSD == best.Budget.MaxCostUSD && b.Budget.MaxMinutes > best.Budget.MaxMinutes) {
			best, found = b, true
		}
	}
	return best, found
}

// nextCorrectionID is the id of the next correction unit: fix-1, fix-2…
func nextCorrectionID(units []contracts.TaskUnitView) string {
	n := 1
	for {
		id := fmt.Sprintf("%s%d", circuit.CorrectionUnitPrefix, n)
		if !slices.ContainsFunc(units, func(u contracts.TaskUnitView) bool { return u.ID == id }) {
			return id
		}
		n++
	}
}

// followCorrection reopens the idea of a task a correction unit reopened:
// the branch is active again, the idea is IMPLEMENTING and a new
// implementation run follows the task. It does nothing for an idea that
// already follows it, so repeating it is harmless.
func (s *Service) followCorrection(ctx context.Context, view contracts.TaskView) error {
	if view.IdeaID == "" || view.Sync == nil || !view.Sync.Reopened {
		return nil
	}
	return s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, view.IdeaID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil || idea.Status != contracts.IdeaReadyToIntegrate || idea.ExecutionID != view.ID {
			return err
		}
		now := s.now()
		if view.IdeaBranchID != "" {
			b, err := q.GetStoryBranchForUpdate(ctx, view.IdeaBranchID)
			if err != nil {
				return err
			}
			if b.Status == contracts.IdeaBranchReady {
				if err := q.SetStoryBranchStatus(ctx, db.SetStoryBranchStatusParams{ID: b.ID, Status: contracts.IdeaBranchActive, UpdatedAt: now}); err != nil {
					return err
				}
			}
		}
		var flow *contracts.FlowRef
		if f := view.Flow; f != nil && f.FlowID != "" {
			flow = &contracts.FlowRef{FlowID: f.FlowID, Name: f.Name, Version: f.Version}
		}
		spec := view.Sync.Unit
		if n := len(view.Units); n > 0 {
			spec = view.Units[n-1].Title
		}
		return s.startImplementation(ctx, q, idea, view, flow, spec, orDefault(idea.ExecutionModel, idea.Model), nil, now)
	})
}
