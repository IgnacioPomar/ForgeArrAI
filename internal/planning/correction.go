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
var legacyCorrectionBudget = contracts.TaskBudget{MaxCostUSD: 5, MaxMinutes: 60}

// CreateCorrection starts the correction of the idea whose integration
// integrationID failed (or went stale): a unit, with the title and spec the
// person reviewed, is appended to its finished task once the target branch
// has been merged into the branch of the idea (see circuit.AppendCorrectionTask).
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
func (s *Service) CreateCorrection(ctx context.Context, storyID, integrationID string, req contracts.CorrectionRequest) (contracts.ExecutionSync, error) {
	title, spec := strings.TrimSpace(redactSecrets(req.Title)), strings.TrimSpace(redactSecrets(req.Spec))
	switch {
	case s.executions == nil:
		return contracts.ExecutionSync{}, conflictf("task execution is not enabled")
	case title == "" || strings.ContainsAny(title, "\r\n"):
		return contracts.ExecutionSync{}, invalidf("the title of the correction is one line that is not empty")
	case spec == "":
		return contracts.ExecutionSync{}, invalidf("the spec of the correction is empty")
	case len(title) > 300 || len(spec) > maxCorrectionText:
		return contracts.ExecutionSync{}, invalidf("the correction is too long")
	}
	q := s.q()
	op, err := q.GetIntegrationOperation(ctx, integrationID)
	if store.IsNoRows(err) || (err == nil && op.StoryID != storyID) {
		return contracts.ExecutionSync{}, ErrNotFound
	}
	if err != nil {
		return contracts.ExecutionSync{}, err
	}
	switch op.Status {
	case contracts.IntegrationOpFailed, contracts.IntegrationOpStale:
	case contracts.IntegrationOpReady:
		return contracts.ExecutionSync{}, conflictf("the integration %s is ready to be published: cancel it before correcting the idea", op.ID)
	default:
		return contracts.ExecutionSync{}, conflictf("the integration %s is %s: only a failed or stale one is corrected", op.ID, op.Status)
	}
	story, err := q.GetStory(ctx, storyID)
	if err != nil {
		return contracts.ExecutionSync{}, err
	}
	if story.Status != contracts.StoryReadyToIntegrate {
		return contracts.ExecutionSync{}, conflictf("the idea is %s: only an idea ready to integrate is corrected", story.Status)
	}
	branch, err := q.GetStoryBranch(ctx, op.StoryBranchID)
	if err != nil {
		return contracts.ExecutionSync{}, err
	}
	if cur, err := q.GetCurrentStoryBranch(ctx, storyID); err != nil || cur.ID != branch.ID || branch.Status != contracts.StoryBranchReady || branch.ExecutionID == "" {
		return contracts.ExecutionSync{}, conflictf("the branch %s of the idea is not ready to be corrected", branch.Name)
	}
	model, effort := orDefault(strings.TrimSpace(req.Model), defaultCorrectionModel), orDefault(strings.TrimSpace(req.Effort), defaultCorrectionEffort)
	switch {
	case model == policy.FableModel:
		return contracts.ExecutionSync{}, invalidf("model %s is only allowed as an approved exception of the selection policy", model)
	case !slices.Contains(legacyEfforts, effort):
		return contracts.ExecutionSync{}, invalidf("effort %q is not allowed for a correction (one of %s)", effort, strings.Join(legacyEfforts, ", "))
	}
	if err := s.checkModel(model); err != nil {
		return contracts.ExecutionSync{}, err
	}
	sel, err := correctionSelection(ctx, q, model, effort)
	if err != nil {
		return contracts.ExecutionSync{}, err
	}
	if err := s.checkRunnableAll(ctx, q, contracts.CapabilityImplement, []string{model}, contracts.RequiredCapabilities(sel)); err != nil {
		return contracts.ExecutionSync{}, err
	}
	view, err := s.executions.Get(ctx, branch.ExecutionID)
	if err != nil {
		return contracts.ExecutionSync{}, integrationExecutionError(err, branch.ExecutionID)
	}
	task := contracts.ExecutionTask{ID: nextCorrectionID(view.Tasks), Title: title, Spec: spec, Model: model, Effort: effort, Selection: sel}
	execution, err := s.executions.AppendCorrectionTask(ctx, branch.ExecutionID, circuit.CorrectionRequest{
		SyncOperation: newID("SY"), Integration: op.ID, Target: branch.Target, Task: task})
	if err != nil {
		return contracts.ExecutionSync{}, integrationExecutionError(err, branch.ExecutionID)
	}
	if execution.Sync == nil {
		return contracts.ExecutionSync{}, fmt.Errorf("the correction of task %s left no sync", branch.ExecutionID)
	}
	return *execution.Sync, nil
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
			TaskSelection: contracts.TaskSelection{Model: model, Effort: effort, Budget: legacyCorrectionBudget, Status: contracts.SelectionLegacy},
			BudgetEnforce: true,
			Legacy:        true,
		}, nil
	}
	band, ok := correctionBand(pol.Bands, model, effort)
	if !ok {
		return nil, conflictf("the selection policy v%d has no band for %s: choose another model", version, model)
	}
	return PinSelection(contracts.TaskSelection{
		PolicyVersion: version, Total: band.Min, Band: &band, Model: model, Effort: effort, Budget: band.Budget, Delegation: pol.Delegation,
		Risk:           contracts.TaskRisk{Level: "R1", Reason: "unidad de corrección"},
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
func nextCorrectionID(tasks []contracts.ExecutionTaskView) string {
	n := 1
	for {
		id := fmt.Sprintf("%s%d", circuit.CorrectionTaskPrefix, n)
		if !slices.ContainsFunc(tasks, func(u contracts.ExecutionTaskView) bool { return u.ID == id }) {
			return id
		}
		n++
	}
}

// followCorrection reopens the idea of a task a correction unit reopened:
// the branch is active again, the idea is IMPLEMENTING and a new
// implementation run follows the task. It does nothing for an idea that
// already follows it, so repeating it is harmless.
func (s *Service) followCorrection(ctx context.Context, view contracts.ExecutionView) error {
	if view.StoryID == "" || view.Sync == nil || !view.Sync.Reopened {
		return nil
	}
	return s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, view.StoryID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil || story.Status != contracts.StoryReadyToIntegrate || story.ExecutionID != view.ID {
			return err
		}
		now := s.now()
		if view.StoryBranchID != "" {
			b, err := q.GetStoryBranchForUpdate(ctx, view.StoryBranchID)
			if err != nil {
				return err
			}
			if b.Status == contracts.StoryBranchReady {
				if err := q.SetStoryBranchStatus(ctx, db.SetStoryBranchStatusParams{ID: b.ID, Status: contracts.StoryBranchActive, UpdatedAt: now}); err != nil {
					return err
				}
			}
		}
		var flow *contracts.FlowRef
		if f := view.Flow; f != nil && f.FlowID != "" {
			flow = &contracts.FlowRef{FlowID: f.FlowID, Name: f.Name, Version: f.Version}
		}
		spec := view.Sync.Task
		if n := len(view.Tasks); n > 0 {
			spec = view.Tasks[n-1].Title
		}
		return s.startImplementation(ctx, q, story, view, flow, spec, orDefault(story.ExecutionModel, story.Model), nil, now)
	})
}
