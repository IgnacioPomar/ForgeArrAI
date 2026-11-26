package planning

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"dor/internal/policy"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// Kinds of the audit events of a unit selection.
const (
	eventScoreEdited       = "score_edited"
	eventExceptionDecided  = "exception_decided"
	maxSelectionTextLength = 2000
)

// mapNotFound turns a missing row into ErrNotFound.
func mapNotFound(err error) error {
	if store.IsNoRows(err) {
		return ErrNotFound
	}
	return err
}

// LatestTaskSelections returns the selections of the units of the latest
// plan version of the idea (version 0 when it has none).
func (s *Service) LatestTaskSelections(ctx context.Context, storyID string) (contracts.TaskSelectionsResponse, error) {
	p, err := latestPlan(ctx, s.q(), storyID)
	if err != nil {
		return contracts.TaskSelectionsResponse{}, err
	}
	if p != nil && p.SelectionPolicyVersion == nil {
		return s.legacySelections(ctx, *p)
	}
	if p == nil {
		if _, err := s.q().GetStory(ctx, storyID); err != nil {
			return contracts.TaskSelectionsResponse{}, mapNotFound(err)
		}
		return contracts.TaskSelectionsResponse{Tasks: []contracts.TaskSelectionView{}}, nil
	}
	return s.selectionsOf(ctx, storyID, int(p.Version))
}

// legacyTask is the selection a unit of a plan version that predates the
// policy gets, and the unit as it is kept. With legacy: run_as_planned the
// unit stays "legacy" and runs as planned, exactly as before it was stored
// (clampLegacyTasks: Fable and the models outside PlanModels are dropped,
// xhigh and max become high); a unit left without a model uses the model of
// the execution (never Fable, see planExecutionTasks). Otherwise it is unscored, without the model of the old plan,
// which is returned apart as an ignored proposal.
func (s *Service) legacyTask(u contracts.PlanTask, pol contracts.SelectionPolicy, version int, ok bool) (contracts.TaskSelection, contracts.PlanTask, *contracts.ProposedSelection) {
	var proposed *contracts.ProposedSelection
	if u.Model != "" || u.Effort != "" {
		proposed = &contracts.ProposedSelection{Model: u.Model, Effort: u.Effort}
	}
	if ok && pol.Legacy == contracts.LegacyRunAsPlanned {
		clamped, _ := clampLegacyTasks([]contracts.PlanTask{u}, s.cfg.PlanModels)
		c := clamped[0]
		// What the clamp dropped or lowered is kept as an ignored proposal.
		if c.Model == u.Model && c.Effort == u.Effort {
			proposed = nil
		}
		return contracts.TaskSelection{
			PolicyVersion: version, Model: c.Model, Effort: c.Effort, Delegation: pol.Delegation, Status: contracts.SelectionLegacy,
		}, c, proposed
	}
	u.Model, u.Effort, u.Complexity = "", "", ""
	return contracts.TaskSelection{
		PolicyVersion: version, Delegation: pol.Delegation, Status: contracts.SelectionUnscored,
		Problems: []string{"the plan predates the selection policy: score the unit"},
	}, u, proposed
}

// legacyViews are the selections a plan version that predates the policy
// would get. Nothing is stored until a person scores one of its units
// (materializeLegacy).
func (s *Service) legacyViews(ctx context.Context, plan db.GetPlanVersionRow) ([]contracts.TaskSelectionView, error) {
	pol, version, ok, err := activePolicy(ctx, s.q())
	if err != nil {
		return nil, err
	}
	tasks := contracts.PlanLeaves(planTasks(plan.Tasks))
	out := make([]contracts.TaskSelectionView, 0, len(tasks))
	for i, u := range tasks {
		sel, _, proposed := s.legacyTask(u, pol, version, ok)
		v := contracts.TaskSelectionView{
			TaskID: u.ID, PlanVersion: int(plan.Version), Position: i, Selection: sel, ProposedIgnored: proposed,
		}
		if u.Parent != nil {
			v.ParentTaskID = u.Parent.ID
		}
		out = append(out, v)
	}
	return out, nil
}

// PlanTaskSelections returns the selections of a plan version.
func (s *Service) PlanTaskSelections(ctx context.Context, storyID string, version int) (contracts.TaskSelectionsResponse, error) {
	plan, err := s.q().GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: storyID, Version: int32(version)})
	if err != nil {
		return contracts.TaskSelectionsResponse{}, mapNotFound(err)
	}
	if plan.SelectionPolicyVersion == nil {
		return s.legacySelections(ctx, db.GetPlanVersionRow(plan))
	}
	return s.selectionsOf(ctx, storyID, version)
}

func (s *Service) legacySelections(ctx context.Context, plan db.GetPlanVersionRow) (contracts.TaskSelectionsResponse, error) {
	views, err := s.legacyViews(ctx, plan)
	return contracts.TaskSelectionsResponse{PlanVersion: int(plan.Version), Tasks: views}, err
}

func (s *Service) selectionsOf(ctx context.Context, storyID string, version int) (contracts.TaskSelectionsResponse, error) {
	tasks, err := s.TaskSelections(ctx, storyID, version)
	if err != nil {
		return contracts.TaskSelectionsResponse{}, err
	}
	return contracts.TaskSelectionsResponse{PlanVersion: version, Tasks: tasks}, nil
}

// EditTaskScores corrects scores of a unit of the latest plan version, with a
// mandatory reason. The server recalculates the selection with the active
// policy (assigned model, effort, budget, checks and status) and audits the
// change; an exception decision does not survive a recalculation, because the
// band it was compared with may have changed. The planner's own assessment is
// kept as delivered.
func (s *Service) EditTaskScores(ctx context.Context, storyID string, version int, taskID string, req contracts.EditTaskScoresRequest) (contracts.TaskSelectionView, error) {
	reason, author := strings.TrimSpace(req.Reason), strings.TrimSpace(req.Author)
	switch {
	case reason == "":
		return contracts.TaskSelectionView{}, invalidf("a reason is required to change the scores")
	case len(reason) > maxSelectionTextLength:
		return contracts.TaskSelectionView{}, invalidf("the reason is longer than %d characters", maxSelectionTextLength)
	case author == "":
		return contracts.TaskSelectionView{}, invalidf("an author is required to change the scores")
	case len(req.Scores) == 0 && req.Risk == nil && !req.WithdrawException:
		return contracts.TaskSelectionView{}, invalidf("no scores, risk or exception request to change")
	}
	seen := map[string]bool{}
	for _, c := range req.Scores {
		if !slices.Contains(contracts.ScoreFactors, c.Factor) {
			return contracts.TaskSelectionView{}, invalidf("unknown factor %q (one of %s)", c.Factor, strings.Join(contracts.ScoreFactors, ", "))
		}
		if c.Points < 0 || c.Points > contracts.MaxScorePerFactor {
			return contracts.TaskSelectionView{}, invalidf("%s: %d is out of 0..%d", c.Factor, c.Points, contracts.MaxScorePerFactor)
		}
		if seen[c.Factor] {
			return contracts.TaskSelectionView{}, invalidf("factor %q repeated", c.Factor)
		}
		seen[c.Factor] = true
	}
	if req.Risk != nil {
		r := *req.Risk
		for _, f := range []*string{&r.Level, &r.Reason, &r.Environment, &r.Permissions, &r.DataClass, &r.Reversibility, &r.ImpactScope} {
			*f = strings.TrimSpace(*f)
			if len(*f) > maxSelectionTextLength {
				return contracts.TaskSelectionView{}, invalidf("a risk field is longer than %d characters", maxSelectionTextLength)
			}
		}
		if !slices.Contains(contracts.TaskRiskLevels, r.Level) {
			return contracts.TaskSelectionView{}, invalidf("risk level %q is not one of %s", r.Level, strings.Join(contracts.TaskRiskLevels, ", "))
		}
		req.Risk = &r
	}
	var out contracts.TaskSelectionView
	err := s.tx(ctx, func(q *db.Queries) error {
		plan, row, sel, approved, err := s.lockSelection(ctx, q, storyID, version, taskID, true)
		if err != nil {
			return err
		}
		// The selection is computed again with the active version, the one
		// the plan will run with (see rowSelection).
		pol, polVersion, ok, err := activePolicy(ctx, q)
		if err != nil {
			return err
		}
		if !ok {
			return conflictf("there is no published selection policy")
		}
		scores := sel.Scores
		var edits []contracts.ScoreEdit
		for _, c := range req.Scores {
			pts := c.Points
			f, _ := scores.Factor(c.Factor)
			if f.Points != nil && *f.Points == pts {
				continue
			}
			f = contracts.FactorScore{Points: &pts, Reason: reason}
			switch c.Factor {
			case contracts.FactorUncertainty:
				scores.Uncertainty = f
			case contracts.FactorCoupling:
				scores.Coupling = f
			case contracts.FactorCoordination:
				scores.Coordination = f
			case contracts.FactorVerification:
				scores.Verification = f
			}
			edits = append(edits, contracts.ScoreEdit{Factor: c.Factor, Points: pts, Reason: reason, Author: author})
		}
		risk := sel.Risk
		riskChanged := req.Risk != nil && *req.Risk != sel.Risk
		if riskChanged {
			risk = *req.Risk
		}
		if req.WithdrawException && sel.Exception == nil {
			return conflictf("unit %s has no exception request to withdraw", taskID)
		}
		if approved {
			var changed *contracts.TaskRisk
			if riskChanged {
				changed = &risk
			}
			if err := approvedEdit(taskID, sel, len(row.Assessment) > 0, len(edits) > 0, changed, req.WithdrawException); err != nil {
				return err
			}
		}
		if len(edits) == 0 && !riskChanged && !req.WithdrawException {
			return conflictf("the scores already have those points")
		}
		a := contracts.TaskAssessment{Scores: scores, Risk: risk}
		var withdrawn *contracts.ExceptionRequest
		if sel.Exception != nil {
			req2 := sel.Exception.Request
			if req.WithdrawException {
				withdrawn = &req2
			} else {
				a.ExceptionRequest = &req2
			}
		}
		next := policy.Select(a, pol)
		if approved && next.Status == contracts.SelectionInvalid {
			// An approved plan never gets a unit no change can unblock. A
			// unit invalid only because of its exception request is stored
			// so: withdrawing the request unblocks it (approvedEdit). One
			// whose own scores and risk are invalid is refused.
			bare := a
			bare.ExceptionRequest = nil
			if own := policy.Select(bare, pol); own.Status == contracts.SelectionInvalid {
				return conflictf("unit %s of the approved plan would become invalid (%s): set a valid risk level (%s) together with the scores", taskID, strings.Join(own.Problems, "; "), strings.Join(contracts.TaskRiskLevels, ", "))
			}
		}
		next.PolicyVersion = polVersion
		next.Edits = append(slices.Clone(sel.Edits), edits...)
		before, err := storedAudit(row)
		if err != nil {
			return err
		}
		if row.PolicyVersion != int32(sel.PolicyVersion) {
			// The selection the active version gave the unit, which the
			// edit replaces.
			before["active"] = selectionAudit(sel)
		}
		payload, _ := json.Marshal(map[string]any{
			"edits": edits, "before": before, "after": selectionAudit(next), "risk_changed": riskChanged,
			"exception_withdrawn": withdrawn,
		})
		out, err = s.saveSelection(ctx, q, plan, row, next, eventScoreEdited, author, reason, payload)
		return err
	})
	return out, err
}

// selectionAudit is what the audit records of a selection.
func selectionAudit(sel contracts.TaskSelection) map[string]any {
	out := map[string]any{"status": sel.Status, "total": sel.Total, "model": sel.Model, "effort": sel.Effort, "policy_version": sel.PolicyVersion}
	if sel.Exception != nil && sel.Exception.Decision != nil {
		out["exception_decision"] = sel.Exception.Decision
	}
	return out
}

// storedAudit is what the audit records of the stored selection of a unit
// before a change: its status and policy version as stored, which the
// change may move to the active version.
func storedAudit(row db.TaskSelection) (map[string]any, error) {
	var stored contracts.TaskSelection
	if err := json.Unmarshal(row.Selection, &stored); err != nil {
		return nil, fmt.Errorf("selection of unit %s: %w", row.TaskID, err)
	}
	stored.Status, stored.PolicyVersion = row.Status, int(row.PolicyVersion)
	return selectionAudit(stored), nil
}

// DecideTaskException approves or rejects the exception request of a unit of
// the latest plan version. The approver is the author; an approved model must
// be one the server allows (the same check that execution makes).
func (s *Service) DecideTaskException(ctx context.Context, storyID string, version int, taskID string, req contracts.DecideTaskExceptionRequest) (contracts.TaskSelectionView, error) {
	reason, author := strings.TrimSpace(req.Reason), strings.TrimSpace(req.Author)
	switch {
	case author == "":
		return contracts.TaskSelectionView{}, invalidf("an approver is required to decide an exception")
	case !req.Approved && reason == "":
		return contracts.TaskSelectionView{}, invalidf("a reason is required to reject an exception")
	case len(reason) > maxSelectionTextLength:
		return contracts.TaskSelectionView{}, invalidf("the reason is longer than %d characters", maxSelectionTextLength)
	}
	var out contracts.TaskSelectionView
	err := s.tx(ctx, func(q *db.Queries) error {
		plan, row, sel, _, err := s.lockSelection(ctx, q, storyID, version, taskID, false)
		if err != nil {
			return err
		}
		if sel.Status != contracts.SelectionExceptionPending || sel.Exception == nil {
			return conflictf("unit %s has no pending exception (status %s)", taskID, sel.Status)
		}
		if req.Approved {
			if m := sel.Exception.Request.Model; m != "" {
				if err := s.checkModel(m); err != nil {
					return err
				}
			}
		}
		d := contracts.ExceptionDecision{Approved: req.Approved, Approver: author, Reason: reason}
		next, err := policy.Decide(sel, d)
		if err != nil {
			return invalidf("%v", err)
		}
		before, err := storedAudit(row)
		if err != nil {
			return err
		}
		if row.PolicyVersion != int32(sel.PolicyVersion) {
			before["active"] = selectionAudit(sel)
		}
		payload, _ := json.Marshal(map[string]any{
			"approved": d.Approved, "request": sel.Exception.Request,
			"model": next.Model, "effort": next.Effort, "status": next.Status, "policy_version": next.PolicyVersion,
			"before": before,
		})
		out, err = s.saveSelection(ctx, q, plan, row, next, eventExceptionDecided, author, reason, payload)
		return err
	})
	return out, err
}

// lockSelection locks the idea and loads the selection of a unit of the
// latest plan version under the active policy version (rowSelection): edits
// and exception decisions work on the selection the plan will run with.
//
// The plan must still be open for changes, with one exception: the approved
// plan version of an idea that is approved or whose implementation failed
// (no task runs it) can have the units changed that the active policy
// version leaves without a runnable selection. A later policy version can
// block a unit of a plan approved before it (an exception that is no longer
// allowed, an approval on behalf of a policy that now requires a person, a
// legacy unit that now must be scored), and this is how a person unblocks
// it; the approval stands, and the execution checks the units again.
//
// With materialize, a plan version that predates the policy (no selection
// rows) gets an unscored selection for each of its units first, and the
// plan version is marked as assessed with the active policy: from then on
// it follows the rules of the policy, not the legacy ones.
func (s *Service) lockSelection(ctx context.Context, q *db.Queries, storyID string, version int, taskID string, materialize bool) (db.GetPlanVersionRow, db.TaskSelection, contracts.TaskSelection, bool, error) {
	var none contracts.TaskSelection
	fail := func(err error) (db.GetPlanVersionRow, db.TaskSelection, contracts.TaskSelection, bool, error) {
		return db.GetPlanVersionRow{}, db.TaskSelection{}, none, false, err
	}
	story, err := lockStory(ctx, q, storyID)
	if err != nil {
		return fail(err)
	}
	approved := false
	if err := checkOpen(story); err != nil {
		if !blockedApprovedPlan(story, version) {
			return fail(err)
		}
		approved = true
	}
	latest, err := latestPlan(ctx, q, storyID)
	if err != nil {
		return fail(err)
	}
	if latest == nil {
		return fail(fmt.Errorf("%w: idea %s has no plan", ErrNotFound, storyID))
	}
	if int(latest.Version) != version {
		return fail(conflictf("only the latest plan version (v%d) can be changed", latest.Version))
	}
	pol, active, ok, err := activePolicy(ctx, q)
	if err != nil {
		return fail(err)
	}
	if !materialize && latest.SelectionPolicyVersion == nil {
		return fail(conflictf("plan v%d predates the selection policy: score the unit first", version))
	}
	if materialize && latest.SelectionPolicyVersion == nil {
		if !slices.ContainsFunc(contracts.PlanLeaves(planTasks(latest.Tasks)), func(u contracts.PlanTask) bool { return u.ID == taskID }) {
			return fail(ErrNotFound)
		}
		if approved && ok && pol.Legacy == contracts.LegacyRunAsPlanned {
			return fail(approvedRunnable(story, version, taskID, contracts.SelectionLegacy))
		}
		if err := s.materializeLegacy(ctx, q, *latest, taskID); err != nil {
			return fail(err)
		}
		if latest, err = latestPlan(ctx, q, storyID); err != nil {
			return fail(err)
		}
	}
	row, err := q.GetTaskSelection(ctx, db.GetTaskSelectionParams{StoryID: storyID, PlanVersion: int32(version), TaskID: taskID})
	if err != nil {
		return fail(mapNotFound(err))
	}
	sel, _, err := rowSelection(row, pol, active, ok)
	if err != nil {
		return fail(err)
	}
	if approved && (sel.Status == contracts.SelectionReady || sel.Status == contracts.SelectionLegacy) {
		return fail(approvedRunnable(story, version, taskID, sel.Status))
	}
	return *latest, row, sel, approved, nil
}

// approvedEdit restricts a change to a blocked unit of an approved plan to
// the one that unblocks it, so that the review approved stays as it was
// (risk only adds safeguards, and the scores fix band, model and budget):
//
//   - exception_pending: only the decision on the exception
//     (DecideTaskException), never an edit;
//   - invalid or exception_rejected because of the exception: only
//     withdrawing it, with no score or risk change;
//   - unscored (a legacy unit the active version requires to score): the
//     scores and the risk. A unit the planner never assessed (legacy, or
//     materialized from a plan that predates the policy) had no risk when
//     the plan was approved, so a person sets it, also in several edits;
//     one the planner assessed keeps its approved risk, which can only be
//     raised (more safeguards), never lowered.
//
// An edit that would leave the unit invalid by its own scores and risk (no
// valid risk level) is refused before it is stored (see EditTaskScores);
// one invalid only because of its exception request is stored, and then
// withdrawing the request unblocks it.
//
// No change after the approval unblocks any other status.
func approvedEdit(taskID string, sel contracts.TaskSelection, assessed, scored bool, risk *contracts.TaskRisk, withdraw bool) error {
	riskChanged := risk != nil
	switch {
	case sel.Status == contracts.SelectionExceptionPending:
		return conflictf("unit %s of the approved plan waits for the decision on its exception: decide it (POST …/units/%s/exception); its scores and risk stay as approved", taskID, taskID)
	case (sel.Status == contracts.SelectionInvalid || sel.Status == contracts.SelectionExceptionRejected) && sel.Exception != nil:
		if !withdraw || scored || riskChanged {
			return conflictf("unit %s of the approved plan is %s because of its exception: only withdrawing it (withdraw_exception, with no score or risk change) unblocks it", taskID, sel.Status)
		}
	case sel.Status == contracts.SelectionUnscored || sel.Status == contracts.SelectionInvalid && sel.Exception == nil && !assessed:
		// (A unit the planner never assessed left invalid without a risk
		// is scored the same way.)
		if withdraw {
			return conflictf("unit %s of the approved plan is %s: only scoring it unblocks it", taskID, sel.Status)
		}
		approved := slices.Index(contracts.TaskRiskLevels, sel.Risk.Level)
		if riskChanged && assessed && approved >= 0 && slices.Index(contracts.TaskRiskLevels, risk.Level) < approved {
			return conflictf("unit %s of the approved plan keeps its approved risk %s: it can only be raised", taskID, sel.Risk.Level)
		}
	default:
		return conflictf("unit %s of the approved plan is %s, which no change after the approval unblocks: publish a policy version that allows it or cancel the idea", taskID, sel.Status)
	}
	return nil
}

// blockedApprovedPlan tells whether version is the approved plan of an idea
// that is approved or whose implementation failed: no task runs it, and the
// units the active policy version blocks can still be changed.
func blockedApprovedPlan(story db.Story, version int) bool {
	return (story.Status == contracts.StoryApproved || story.Status == contracts.StoryImplementationFailed) &&
		story.ApprovedPlanVersion != nil && int(*story.ApprovedPlanVersion) == version
}

// approvedRunnable refuses a change to a unit of an approved plan that can
// run as it is.
func approvedRunnable(story db.Story, version int, taskID, status string) error {
	return conflictf("the idea is %s: in its approved plan v%d only the units without a runnable selection under the active selection policy can be changed, and unit %s is %s", story.Status, version, taskID, status)
}

// saveSelection stores the new selection of a unit, mirrors the model,
// effort and complexity in the unit of the plan (the copy execution reads)
// and audits the change.
func (s *Service) saveSelection(ctx context.Context, q *db.Queries, plan db.GetPlanVersionRow, row db.TaskSelection, next contracts.TaskSelection, kind, author, reason string, payload json.RawMessage) (contracts.TaskSelectionView, error) {
	now := s.now()
	raw, err := json.Marshal(next)
	if err != nil {
		return contracts.TaskSelectionView{}, err
	}
	if err := q.UpdateTaskSelection(ctx, db.UpdateTaskSelectionParams{
		StoryID: row.StoryID, PlanVersion: row.PlanVersion, TaskID: row.TaskID,
		Selection: raw, Status: next.Status, PolicyVersion: int32(next.PolicyVersion), UpdatedAt: now,
	}); err != nil {
		return contracts.TaskSelectionView{}, err
	}
	if err := q.InsertTaskSelectionEvent(ctx, db.InsertTaskSelectionEventParams{
		StoryID: row.StoryID, PlanVersion: row.PlanVersion, TaskID: row.TaskID, Kind: kind,
		Author: author, Reason: reason, Payload: payload, CreatedAt: now,
	}); err != nil {
		return contracts.TaskSelectionView{}, err
	}
	// The leaf of the tree (a task without subtasks, or a subtask) mirrors
	// its selection.
	tasks := planTasks(plan.Tasks)
	mirror := func(u *contracts.PlanTask) {
		if u.ID != row.TaskID {
			return
		}
		u.Model, u.Effort, u.Complexity = "", "", ""
		if scored(next.Status) {
			u.Complexity = policy.DeriveComplexity(next.Total)
		}
		if next.Status == contracts.SelectionReady {
			u.Model, u.Effort = next.Model, next.Effort
		}
	}
	for i := range tasks {
		if len(tasks[i].Subtasks) == 0 {
			mirror(&tasks[i])
		}
		for j := range tasks[i].Subtasks {
			mirror(&tasks[i].Subtasks[j])
		}
	}
	rawTasks, err := json.Marshal(tasks)
	if err != nil {
		return contracts.TaskSelectionView{}, err
	}
	if err := q.UpdatePlanVersionTasks(ctx, db.UpdatePlanVersionTasksParams{StoryID: row.StoryID, Version: row.PlanVersion, Tasks: rawTasks}); err != nil {
		return contracts.TaskSelectionView{}, err
	}
	view := contracts.TaskSelectionView{TaskID: row.TaskID, PlanVersion: int(row.PlanVersion), Position: int(row.Position), Selection: next, UpdatedAt: now}
	if len(row.Assessment) > 0 {
		view.Assessment = &contracts.TaskAssessment{}
		if err := json.Unmarshal(row.Assessment, view.Assessment); err != nil {
			return contracts.TaskSelectionView{}, err
		}
	}
	if len(row.ProposedIgnored) > 0 {
		view.ProposedIgnored = &contracts.ProposedSelection{}
		if err := json.Unmarshal(row.ProposedIgnored, view.ProposedIgnored); err != nil {
			return contracts.TaskSelectionView{}, err
		}
	}
	return view, nil
}

// materializeLegacy stores an unscored selection for every unit of a plan
// version that predates the policy and marks it as assessed with the active
// policy. The model and effort the old plan carried are kept apart as
// ignored proposals and cleared from the units, which the policy assigns.
//
// With legacy: run_as_planned the other units keep running as planned
// (status legacy, see legacyTask); the unit being scored always starts
// unscored, since scoring it is what hands it to the policy.
func (s *Service) materializeLegacy(ctx context.Context, q *db.Queries, plan db.GetPlanVersionRow, target string) error {
	pol, version, ok, err := activePolicy(ctx, q)
	if err != nil {
		return err
	}
	if !ok {
		return conflictf("there is no published selection policy")
	}
	now := s.now()
	tree := planTasks(plan.Tasks)
	planned := contracts.PlanLeaves(tree)
	sels := make([]taskSelection, 0, len(planned))
	for _, u := range planned {
		us := taskSelection{}
		if u.ID == target {
			us.selection, us.task, us.proposed = s.legacyTask(contracts.PlanTask{ID: u.ID, Title: u.Title, Goal: u.Goal, ScopeMarkdown: u.ScopeMarkdown, Model: u.Model, Effort: u.Effort}, contracts.SelectionPolicy{}, version, false)
			us.task.Complexity, us.task.ComplexityReason, us.task.Assessment = "", "", nil
		} else {
			us.selection, us.task, us.proposed = s.legacyTask(u, pol, version, true)
		}
		us.task.Parent = u.Parent
		sels = append(sels, us)
	}
	leaves := make([]contracts.PlanTask, 0, len(sels))
	for i, us := range sels {
		selRaw, err := json.Marshal(us.selection)
		if err != nil {
			return err
		}
		var proposedRaw json.RawMessage
		if us.proposed != nil {
			if proposedRaw, err = json.Marshal(us.proposed); err != nil {
				return err
			}
		}
		if err := q.InsertTaskSelection(ctx, db.InsertTaskSelectionParams{
			StoryID: plan.StoryID, PlanVersion: plan.Version, TaskID: us.task.ID, ParentTaskID: parentTaskID(us.task), Position: int32(i),
			Selection: selRaw, Status: us.selection.Status, PolicyVersion: int32(version), ProposedIgnored: proposedRaw, CreatedAt: now,
		}); err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"status": us.selection.Status, "policy_version": version, "proposed_ignored": us.proposed, "legacy_plan": true})
		if err := q.InsertTaskSelectionEvent(ctx, db.InsertTaskSelectionEventParams{
			StoryID: plan.StoryID, PlanVersion: plan.Version, TaskID: us.task.ID, Kind: "assessed", Author: "server",
			Reason: "plan that predates the selection policy", Payload: payload, CreatedAt: now,
		}); err != nil {
			return err
		}
		leaves = append(leaves, us.task)
	}
	raw, err := json.Marshal(contracts.WithLeaves(tree, leaves))
	if err != nil {
		return err
	}
	if err := q.UpdatePlanVersionTasks(ctx, db.UpdatePlanVersionTasksParams{StoryID: plan.StoryID, Version: plan.Version, Tasks: raw}); err != nil {
		return err
	}
	v := int32(version)
	return q.SetPlanSelectionPolicyVersion(ctx, db.SetPlanSelectionPolicyVersionParams{StoryID: plan.StoryID, Version: plan.Version, SelectionPolicyVersion: &v})
}
