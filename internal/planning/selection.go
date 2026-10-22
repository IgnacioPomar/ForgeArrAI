package planning

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"dor/internal/policy"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// Authors recorded in the audit of the unit selections.
const (
	authorPlanner = "planner"
	// policySection is the plan section of the findings of the selection
	// policy, followed by the unit id.
	policySection = "units/"
)

// activePolicy returns the latest published selection policy and its
// version; ok is false when none is published.
func activePolicy(ctx context.Context, q *db.Queries) (p contracts.SelectionPolicy, version int, ok bool, err error) {
	v, err := q.LatestPublishedSelectionPolicy(ctx)
	if store.IsNoRows(err) {
		return p, 0, false, nil
	}
	if err != nil {
		return p, 0, false, err
	}
	if err := json.Unmarshal(v.PolicyJson, &p); err != nil {
		return p, 0, false, fmt.Errorf("selection policy %d: %w", v.Version, err)
	}
	return p, int(v.Version), true, nil
}

// rowSelection is the selection of a stored unit under the active policy
// version (pol, version; ok false when none is published, which leaves the
// stored one): the one every step before the execution works with, so that
// what a person reviews, edits, decides and approves is what runs. A unit
// assessed with another version is selected again with the active one
// (reselect); assessed is then the version it was assessed with (0
// otherwise). The status is the one of the row.
func rowSelection(row db.TaskSelection, pol contracts.SelectionPolicy, version int, ok bool) (sel contracts.TaskSelection, assessed int, err error) {
	if err := json.Unmarshal(row.Selection, &sel); err != nil {
		return sel, 0, fmt.Errorf("selection of unit %s: %w", row.TaskID, err)
	}
	sel.Status, sel.PolicyVersion = row.Status, int(row.PolicyVersion)
	if !ok || sel.PolicyVersion == version {
		return sel, 0, nil
	}
	return reselect(sel, pol, version), sel.PolicyVersion, nil
}

// taskSelection is the selection computed for a unit of a new plan version.
type taskSelection struct {
	task       contracts.PlanTask
	assessment *contracts.TaskAssessment
	selection  contracts.TaskSelection
	proposed   *contracts.ProposedSelection
}

// selectTasks computes the selection of every unit with the policy (ok false
// when there is none). A model or effort proposed by the planner is never
// read: it is cleared from the unit and kept apart for the audit; a ready
// unit carries instead the model and effort the policy assigned. The
// complexity of the unit is derived from its total when the scores are
// valid, so the "complexity:" conditions and model_by_complexity keep
// working.
func selectTasks(tasks []contracts.PlanTask, pol contracts.SelectionPolicy, version int, ok bool) []taskSelection {
	out := make([]taskSelection, 0, len(tasks))
	for _, u := range tasks {
		us := taskSelection{assessment: u.Assessment}
		if u.Model != "" || u.Effort != "" {
			us.proposed = &contracts.ProposedSelection{Model: u.Model, Effort: u.Effort}
		}
		u.Model, u.Effort, u.Complexity = "", "", ""
		switch {
		case !ok:
			us.selection = contracts.TaskSelection{Status: contracts.SelectionInvalid, Problems: []string{"there is no published selection policy"}}
		case u.Assessment == nil:
			us.selection = contracts.TaskSelection{Delegation: pol.Delegation, Status: contracts.SelectionUnscored, Problems: []string{"the planner delivered no assessment"}}
		default:
			us.selection = policy.Select(*u.Assessment, pol)
		}
		us.selection.PolicyVersion = version
		if scored(us.selection.Status) {
			u.Complexity = policy.DeriveComplexity(us.selection.Total)
		}
		if us.selection.Status == contracts.SelectionReady {
			// A copy of what the server assigned, for the views and the
			// execution; the stored selection is the reference.
			u.Model, u.Effort = us.selection.Model, us.selection.Effort
		}
		us.task = u
		out = append(out, us)
	}
	return out
}

// scored tells whether the scores of a selection with this status are
// complete and valid.
func scored(status string) bool {
	return status != contracts.SelectionUnscored && status != contracts.SelectionInvalid
}

// storeSelections records the selections of the units of plan version
// r.Round with their audit. The units whose scores are invalid or missing
// go back to the planner as findings of the policy, already sent to the
// next round; until then they block the approval of the plan version. So
// does a ready plan without units, which the policy cannot assess. An
// exception request leaves its unit in exception_pending for a person.
func (s *Service) storeSelections(ctx context.Context, q *db.Queries, story db.Story, r db.Run, planStatus string, sels []taskSelection, now time.Time) error {
	var findings []db.InsertFindingParams
	for i, us := range sels {
		selRaw, err := json.Marshal(us.selection)
		if err != nil {
			return err
		}
		var assessRaw, proposedRaw json.RawMessage
		if us.assessment != nil {
			if assessRaw, err = json.Marshal(us.assessment); err != nil {
				return err
			}
		}
		if us.proposed != nil {
			if proposedRaw, err = json.Marshal(us.proposed); err != nil {
				return err
			}
			s.log.Warn("model proposed by the planner ignored", "idea_id", story.ID, "round", r.Round, "unit", us.task.ID, "model", us.proposed.Model, "effort", us.proposed.Effort)
		}
		if err := q.InsertTaskSelection(ctx, db.InsertTaskSelectionParams{
			StoryID: story.ID, PlanVersion: r.Round, TaskID: us.task.ID, ParentTaskID: parentTaskID(us.task), Position: int32(i),
			Assessment: assessRaw, Selection: selRaw, Status: us.selection.Status,
			PolicyVersion: int32(us.selection.PolicyVersion), ProposedIgnored: proposedRaw, CreatedAt: now,
		}); err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{
			"status": us.selection.Status, "total": us.selection.Total, "policy_version": us.selection.PolicyVersion,
			"model": us.selection.Model, "effort": us.selection.Effort, "proposed_ignored": us.proposed,
		})
		if err := q.InsertTaskSelectionEvent(ctx, db.InsertTaskSelectionEventParams{
			StoryID: story.ID, PlanVersion: r.Round, TaskID: us.task.ID, Kind: "assessed", Author: authorPlanner,
			Payload: payload, CreatedAt: now,
		}); err != nil {
			return err
		}
		if d := us.selection.Exception; d != nil && d.Decision != nil {
			// The policy does not require approval: the exception was
			// approved on its behalf.
			payload, _ := json.Marshal(d)
			if err := q.InsertTaskSelectionEvent(ctx, db.InsertTaskSelectionEventParams{
				StoryID: story.ID, PlanVersion: r.Round, TaskID: us.task.ID, Kind: "exception_decided", Author: d.Decision.Approver,
				Reason: d.Decision.Reason, Payload: payload, CreatedAt: now,
			}); err != nil {
				return err
			}
		}
		if !scored(us.selection.Status) {
			findings = append(findings, policyFinding(story.ID, us, len(findings)))
		}
	}
	if len(sels) == 0 && planStatus == contracts.PlanReady {
		findings = append(findings, db.InsertFindingParams{
			ID: newID("F"), StoryID: story.ID, Key: "policy_units", Severity: "major", PlanSection: policySection,
			Title:      "El plan no tiene unidades de desarrollo",
			Detail:     "the plan is ready but has no units of development: the selection policy has nothing to assess and the plan cannot be approved",
			Suggestion: "Divide el plan en al menos una unidad de desarrollo con su evaluación (puntuaciones, riesgo y, si hace falta, solicitud de excepción).",
		})
	}
	if len(findings) == 0 {
		return nil
	}
	reviewID := newID("V")
	if err := q.InsertReview(ctx, db.InsertReviewParams{
		ID: reviewID, StoryID: story.ID, PlanVersion: r.Round, RunID: r.ID, CreatedAt: now,
		Summary: fmt.Sprintf("Política de selección: %d hallazgo(s) en las unidades del plan.", len(findings)),
	}); err != nil {
		return err
	}
	for _, f := range findings {
		f.ReviewID = reviewID
		if err := q.InsertFinding(ctx, f); err != nil {
			return err
		}
		if err := q.TriageFinding(ctx, db.TriageFindingParams{ID: f.ID, Triage: contracts.TriageSentToPlanner, TriageNote: "generado por la política de selección", TriagedAt: &now}); err != nil {
			return err
		}
	}
	return nil
}

// policyFinding is the finding sent back to the planner for a unit whose
// scores are invalid or missing.
func policyFinding(storyID string, us taskSelection, position int) db.InsertFindingParams {
	title := fmt.Sprintf("Unidad %q: puntuación no válida", us.task.ID)
	if us.selection.Status == contracts.SelectionUnscored {
		title = fmt.Sprintf("Unidad %q: sin puntuar", us.task.ID)
	}
	return db.InsertFindingParams{
		ID: newID("F"), StoryID: storyID, Key: "policy_" + us.task.ID, Severity: "major",
		PlanSection: policySection + us.task.ID, Title: title, Detail: strings.Join(us.selection.Problems, "; "),
		Suggestion: "Puntúa los cuatro factores de 0 a 2 con su motivo, indica el nivel de riesgo (R0..R3) y, si pides una excepción, que sea un modelo y un esfuerzo permitidos con su justificación.",
		Position:   int32(position),
	}
}

// TaskSelections returns the selections of the units of a plan version, in
// the order of the plan, under the active policy version (see rowSelection):
// a unit assessed with another version shows the selection the active one
// gives it, with the version it was assessed with.
func (s *Service) TaskSelections(ctx context.Context, storyID string, planVersion int) ([]contracts.TaskSelectionView, error) {
	rows, err := s.q().ListTaskSelections(ctx, db.ListTaskSelectionsParams{StoryID: storyID, PlanVersion: int32(planVersion)})
	if err != nil {
		return nil, err
	}
	pol, version, ok, err := activePolicy(ctx, s.q())
	if err != nil {
		return nil, err
	}
	out := []contracts.TaskSelectionView{}
	for _, row := range rows {
		v := contracts.TaskSelectionView{TaskID: row.TaskID, PlanVersion: int(row.PlanVersion), Position: int(row.Position), UpdatedAt: row.UpdatedAt}
		if row.ParentTaskID != nil {
			v.ParentTaskID = *row.ParentTaskID
		}
		if v.Selection, v.AssessedPolicyVersion, err = rowSelection(row, pol, version, ok); err != nil {
			return nil, err
		}
		if len(row.Assessment) > 0 {
			v.Assessment = &contracts.TaskAssessment{}
			if err := json.Unmarshal(row.Assessment, v.Assessment); err != nil {
				return nil, fmt.Errorf("assessment of unit %s: %w", row.TaskID, err)
			}
		}
		if len(row.ProposedIgnored) > 0 {
			v.ProposedIgnored = &contracts.ProposedSelection{}
			if err := json.Unmarshal(row.ProposedIgnored, v.ProposedIgnored); err != nil {
				return nil, fmt.Errorf("proposed selection of unit %s: %w", row.TaskID, err)
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// checkSelectionsReady refuses a plan version with a unit whose selection
// under the active policy version (rowSelection) cannot run: unscored,
// invalid, exception_pending or exception_rejected. It reads the stored
// selection, never the triage of the findings. A plan version assessed under the policy must have at least one
// unit with a selection: otherwise it would run as one implicit unit with
// the model of the execution, outside the policy.
//
// A plan version that predates the policy (no policy version recorded)
// follows the legacy rule of the active policy when it has units:
// require_scoring refuses it until it is scored or planned again;
// run_as_planned lets it run with the model and effort of its units, which
// the caller restricts with clampLegacyTasks (runAsPlanned is true). Without
// units it keeps running as one implicit unit, as before the policy.
func checkSelectionsReady(ctx context.Context, q *db.Queries, storyID string, version int32) (runAsPlanned bool, err error) {
	plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: storyID, Version: version})
	if err != nil {
		return false, err
	}
	if plan.SelectionPolicyVersion == nil {
		if len(planTasks(plan.Tasks)) == 0 {
			return false, nil
		}
		pol, _, ok, err := activePolicy(ctx, q)
		if err != nil {
			return false, err
		}
		if ok && pol.Legacy == contracts.LegacyRunAsPlanned {
			return true, nil
		}
		return false, conflictf("plan v%d predates the selection policy and its units are not scored (legacy: %s); score them in the UI or plan again", version, contracts.LegacyRequireScoring)
	}
	rows, err := q.ListTaskSelections(ctx, db.ListTaskSelectionsParams{StoryID: storyID, PlanVersion: version})
	if err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, conflictf("plan v%d has no units of development the selection policy could assess; plan again", version)
	}
	pol, active, ok, err := activePolicy(ctx, q)
	if err != nil {
		return false, err
	}
	var blocked blockedTasks
	for _, row := range rows {
		sel, _, err := rowSelection(row, pol, active, ok)
		if err != nil {
			return false, err
		}
		if sel.Status != contracts.SelectionReady && sel.Status != contracts.SelectionLegacy {
			blocked.add(row.TaskID, sel)
		}
	}
	if len(blocked.tasks) > 0 {
		return false, conflictf("units of plan v%d without a runnable selection under the active selection policy v%d: %s; %s", version, active, blocked, unblockHint)
	}
	return false, nil
}

// legacyEfforts are the efforts a unit of a plan that predates the policy
// keeps under run_as_planned; xhigh and max become high.
var legacyEfforts = []string{"low", "medium", "high"}

// clampLegacyTasks restricts the units of a plan that predates the policy
// run as planned: a model outside models, or claude-fable-5-1 (only an
// approved exception may use it), is cleared so that the model of the
// execution applies, and xhigh or max become high. Each correction is a
// warning for the report.
func clampLegacyTasks(tasks []contracts.PlanTask, models []string) ([]contracts.PlanTask, []string) {
	var warnings []string
	out := make([]contracts.PlanTask, len(tasks))
	for i, u := range tasks {
		if u.Model != "" && (u.Model == policy.FableModel || !slices.Contains(models, u.Model)) {
			warnings = append(warnings, fmt.Sprintf("unidad %d (%s, legacy): el modelo %q no está permitido sin una excepción aprobada; se usa el de la ejecución", i+1, u.Title, u.Model))
			u.Model = ""
		}
		if u.Effort != "" && !slices.Contains(legacyEfforts, u.Effort) {
			warnings = append(warnings, fmt.Sprintf("unidad %d (%s, legacy): el esfuerzo %q se limita a high", i+1, u.Title, u.Effort))
			u.Effort = "high"
		}
		out[i] = u
	}
	return out, warnings
}

// checkAssignedModels refuses the units of a plan of the policy whose
// assigned model (band or approved exception) is empty or no longer allowed
// by the server: such a unit runs on the model the policy assigned or not
// at all, and never falls back to the model of the execution (which executionTasks
// would do). The exception are the units kept as legacy (legacy:
// run_as_planned), which run as planned and may have no model, like the
// units of a plan that predates the policy. It is one step of
// planExecutionTasks; plans that predate the policy are restricted by the other
// steps.
func (s *Service) checkAssignedModels(plan db.GetPlanVersionRow, tasks []contracts.PlanTask, legacy map[string]bool) error {
	if plan.SelectionPolicyVersion == nil {
		return nil
	}
	var refused []string
	for _, u := range tasks {
		if (u.Model == "" && !legacy[u.ID]) || (u.Model != "" && s.checkModel(u.Model) != nil) {
			refused = append(refused, fmt.Sprintf("%s (%q)", u.ID, u.Model))
		}
	}
	if len(refused) > 0 {
		return conflictf("units of plan v%d have a model assigned by the selection policy that the server does not allow: %s; allow the model or plan again", plan.Version, strings.Join(refused, ", "))
	}
	return nil
}

// planExecutionTasks turns an approved plan version into the units of a task with
// model as the model of the execution, applying every rule of the selection
// policy in one place. Every path that creates or replans a task from a plan
// (launch and the continue of a redesign) goes through it:
//
//  1. checkSelectionsReady: no unit without a runnable selection, the legacy
//     rule of the policy for plans that predate it;
//  2. clampLegacyTasks for a legacy plan run as planned;
//  3. selectionSnapshots: the selection of every unit under the active policy
//     version (computed again when the plan was assessed with another one),
//     which fixes its model, effort and complexity (never the copy in the
//     plan units);
//  4. Fable never as the fallback model of a legacy plan (its implicit unit
//     or a unit without an allowed model);
//  5. checkAssignedModels: a unit of the policy keeps its assigned model;
//  6. executionTasks, which pins the snapshots in the units of the task.
func (s *Service) planExecutionTasks(ctx context.Context, q *db.Queries, plan db.GetPlanVersionRow, model string) (tasks []contracts.ExecutionTask, models, warnings []string, err error) {
	runAsPlanned, err := checkSelectionsReady(ctx, q, plan.StoryID, plan.Version)
	if err != nil {
		return nil, nil, nil, err
	}
	original := contracts.PlanLeaves(planTasks(plan.Tasks))
	planned := original
	var legacyWarnings []string
	if runAsPlanned {
		planned, legacyWarnings = clampLegacyTasks(planned, s.cfg.PlanModels)
	}
	snaps, policyWarnings, err := s.selectionSnapshots(ctx, q, plan, original, planned, runAsPlanned)
	if err != nil {
		return nil, nil, nil, err
	}
	// Units kept as legacy of a plan scored in part.
	legacy := map[string]bool{}
	for id, snap := range snaps {
		legacy[id] = snap.Legacy
	}
	// Fable is only allowed as an approved exception, which a legacy unit
	// (or a plan that predates the policy) cannot have: none may fall back
	// to it as the model of the execution.
	if model == policy.FableModel && (plan.SelectionPolicyVersion == nil && len(planned) == 0 ||
		slices.ContainsFunc(planned, func(u contracts.PlanTask) bool {
			return u.Model == "" && (plan.SelectionPolicyVersion == nil || legacy[u.ID])
		})) {
		return nil, nil, nil, conflictf("plan v%d predates the selection policy: its implicit unit or units without an allowed model would fall back to %s, which is only allowed as an approved exception; choose another execution model", plan.Version, policy.FableModel)
	}
	if err := s.checkAssignedModels(plan, planned, legacy); err != nil {
		return nil, nil, nil, err
	}
	tasks, models, warnings, err = s.executionTasks(planned, model, snaps)
	if err != nil {
		return nil, nil, nil, err
	}
	return tasks, models, slices.Concat(legacyWarnings, policyWarnings, warnings), nil
}

// selectionSnapshots builds the snapshot each unit of the plan version will
// pin in the task, by unit id. It changes planned in place: a unit whose
// selection is ready takes the model, the effort and the complexity of its
// selection, the reference (the copy in the plan units is only a mirror).
//
// The selection is always the one of the active policy version: publishing
// a version changes nothing in the tasks already created, and applies from
// the next execution on. A plan assessed under the policy keeps its stored
// scores (with their edits), risk and exception request; when it was
// assessed with another version, its selection is computed again with the
// active one (reselect), and the snapshot records the version it was
// assessed with. A unit the active version leaves without a runnable
// selection refuses the execution: plan again. Its units kept as legacy run
// as planned only while the active version allows it (run_as_planned).
//
// A plan that predates the policy and runs as planned gets a legacy snapshot
// for each unit, stamped with the active policy version; without
// run_as_planned it has none (an implicit unit).
func (s *Service) selectionSnapshots(ctx context.Context, q *db.Queries, plan db.GetPlanVersionRow, original, planned []contracts.PlanTask, runAsPlanned bool) (map[string]*contracts.SelectionSnapshot, []string, error) {
	snaps := map[string]*contracts.SelectionSnapshot{}
	if plan.SelectionPolicyVersion == nil && !runAsPlanned {
		return snaps, nil, nil
	}
	pol, version, ok, err := activePolicy(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, conflictf("there is no published selection policy")
	}
	if plan.SelectionPolicyVersion == nil {
		for i, u := range planned {
			snap := &contracts.SelectionSnapshot{
				TaskSelection: contracts.TaskSelection{PolicyVersion: version, Model: u.Model, Effort: u.Effort, Delegation: pol.Delegation, Status: contracts.SelectionLegacy},
				Complexity:    u.Complexity,
				Legacy:        true,
			}
			if o := original[i]; o.Model != u.Model || o.Effort != u.Effort {
				// What clampLegacyTasks dropped or lowered.
				snap.ProposedIgnored, _ = json.Marshal(contracts.ProposedSelection{Model: o.Model, Effort: o.Effort})
			}
			snaps[u.ID] = snap
		}
		return snaps, nil, nil
	}
	rows, err := q.ListTaskSelections(ctx, db.ListTaskSelectionsParams{StoryID: plan.StoryID, PlanVersion: plan.Version})
	if err != nil {
		return nil, nil, err
	}
	byTask := make(map[string]db.TaskSelection, len(rows))
	for _, r := range rows {
		byTask[r.TaskID] = r
	}
	var warnings []string
	var blocked blockedTasks
	for i := range planned {
		u := &planned[i]
		row, ok := byTask[u.ID]
		if !ok {
			return nil, nil, conflictf("unit %s of plan v%d has no selection of the policy; plan again", u.ID, plan.Version)
		}
		var stored contracts.TaskSelection
		if err := json.Unmarshal(row.Selection, &stored); err != nil {
			return nil, nil, fmt.Errorf("selection of unit %s: %w", u.ID, err)
		}
		sel, assessed, err := rowSelection(row, pol, version, true)
		if err != nil {
			return nil, nil, err
		}
		if assessed != 0 && (sel.Status != row.Status || sel.Model != stored.Model || sel.Effort != stored.Effort || sel.Budget != stored.Budget) {
			warnings = append(warnings, fmt.Sprintf("unidad %s: la política v%d cambia su selección (evaluada con v%d): %s %s/%s → %s %s/%s",
				u.ID, version, assessed, row.Status, stored.Model, stored.Effort, sel.Status, sel.Model, sel.Effort))
		}
		snap := &contracts.SelectionSnapshot{TaskSelection: sel, AssessedPolicyVersion: assessed, ProposedIgnored: row.ProposedIgnored}
		switch sel.Status {
		case contracts.SelectionReady:
			snap = PinSelection(sel, pol, assessed, row.ProposedIgnored)
			u.Model, u.Effort, u.Complexity = sel.Model, sel.Effort, snap.Complexity
		case contracts.SelectionLegacy:
			snap.Legacy = true
			snap.Complexity = u.Complexity
		default:
			blocked.add(u.ID, sel)
			continue
		}
		snaps[u.ID] = snap
	}
	if len(blocked.tasks) > 0 {
		return nil, nil, conflictf("units of plan v%d without a runnable selection under the active selection policy v%d: %s; %s", plan.Version, version, blocked, unblockHint)
	}
	return snaps, warnings, nil
}

// PinSelection is the snapshot a task pins for a unit whose selection is ready
// under the policy pol: the selection, the budget switches and thresholds of
// the policy, the complexity derived from the points, the version the plan
// was assessed with (0 when it was assessed with the active one) and the
// model the planner proposed and was ignored (nil when none). The task
// copies it when it is created, and the planner builds it the same way.
func PinSelection(sel contracts.TaskSelection, pol contracts.SelectionPolicy, assessed int, proposed json.RawMessage) *contracts.SelectionSnapshot {
	return &contracts.SelectionSnapshot{
		TaskSelection:         sel,
		AssessedPolicyVersion: assessed,
		ProposedIgnored:       proposed,
		BudgetEnforce:         pol.Budget.Enforce,
		Thresholds:            slices.Clone(pol.Budget.Thresholds),
		Complexity:            policy.DeriveComplexity(sel.Total),
	}
}

// unblockHint names what unblocks the units of a plan, approved or not:
// scoring them, deciding their exception or withdrawing one the active
// policy no longer allows, in the review of the plan (see lockSelection).
const unblockHint = "score them, decide their exception or withdraw one that is no longer allowed (PATCH …/units/{unit}/scores, POST …/units/{unit}/exception); an approved plan keeps its approval"

// blockedTasks lists the units whose selection cannot run, each with its
// status, followed by their problems.
type blockedTasks struct{ tasks, problems []string }

func (b *blockedTasks) add(id string, sel contracts.TaskSelection) {
	b.tasks = append(b.tasks, fmt.Sprintf("%s (%s)", id, sel.Status))
	if len(sel.Problems) > 0 {
		b.problems = append(b.problems, id+": "+strings.Join(sel.Problems, "; "))
	}
}

func (b blockedTasks) String() string {
	out := strings.Join(b.tasks, ", ")
	if len(b.problems) > 0 {
		out += " [" + strings.Join(b.problems, " | ") + "]"
	}
	return out
}

// reselect computes again, with the policy version (the active one), the
// selection of a unit assessed with another version: from its stored scores
// (their edits included, which are kept), risk and exception request. A
// decision of a person on the exception still applies when the new version
// leaves the same request pending; an approval on behalf of the policy
// (AutoApprover) does not, since the new version may require a person. A
// legacy unit stays legacy, with the delegation of the new version, while
// the new version lets units run as planned; otherwise it must be scored.
func reselect(stored contracts.TaskSelection, pol contracts.SelectionPolicy, version int) contracts.TaskSelection {
	if stored.Status == contracts.SelectionLegacy {
		next := stored
		next.PolicyVersion, next.Delegation = version, pol.Delegation
		if pol.Legacy != contracts.LegacyRunAsPlanned {
			next.Model, next.Effort, next.Status = "", "", contracts.SelectionUnscored
			next.Problems = []string{fmt.Sprintf("kept as legacy (%s), but the selection policy v%d requires scoring (legacy: %s): score the unit", contracts.LegacyRunAsPlanned, version, pol.Legacy)}
		}
		return next
	}
	a := contracts.TaskAssessment{Scores: stored.Scores, Risk: stored.Risk}
	var decision *contracts.ExceptionDecision
	if ex := stored.Exception; ex != nil {
		r := ex.Request
		a.ExceptionRequest = &r
		if d := ex.Decision; d != nil && d.Approver != policy.AutoApprover {
			decision = d
		}
	}
	next := policy.Select(a, pol)
	if decision != nil && next.Status == contracts.SelectionExceptionPending {
		if decided, err := policy.Decide(next, *decision); err == nil {
			next = decided
		}
	}
	next.PolicyVersion = version
	next.Edits = slices.Clone(stored.Edits)
	return next
}

// parentTaskID is the task a leaf of the plan is a subtask of; nil for a task.
func parentTaskID(leaf contracts.PlanTask) *string {
	if leaf.Parent == nil {
		return nil
	}
	return &leaf.Parent.ID
}
