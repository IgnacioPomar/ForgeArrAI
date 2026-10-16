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

// LatestUnitSelections returns the selections of the units of the latest
// plan version of the idea (version 0 when it has none).
func (s *Service) LatestUnitSelections(ctx context.Context, ideaID string) (contracts.UnitSelectionsResponse, error) {
	p, err := latestPlan(ctx, s.q(), ideaID)
	if err != nil {
		return contracts.UnitSelectionsResponse{}, err
	}
	if p != nil && p.SelectionPolicyVersion == nil {
		return s.legacySelections(ctx, *p)
	}
	if p == nil {
		if _, err := s.q().GetIdea(ctx, ideaID); err != nil {
			return contracts.UnitSelectionsResponse{}, mapNotFound(err)
		}
		return contracts.UnitSelectionsResponse{Units: []contracts.UnitSelectionView{}}, nil
	}
	return s.selectionsOf(ctx, ideaID, int(p.Version))
}

// legacyUnit is the selection a unit of a plan version that predates the
// policy gets, and the unit as it is kept. With legacy: run_as_planned the
// unit stays "legacy" and runs as planned, exactly as before it was stored
// (clampLegacyUnits: Fable and the models outside PlanModels are dropped,
// xhigh and max become high); a unit left without a model uses the model of
// the execution (never Fable, see planTaskUnits). Otherwise it is unscored, without the model of the old plan,
// which is returned apart as an ignored proposal.
func (s *Service) legacyUnit(u contracts.PlanUnit, pol contracts.SelectionPolicy, version int, ok bool) (contracts.UnitSelection, contracts.PlanUnit, *contracts.ProposedSelection) {
	var proposed *contracts.ProposedSelection
	if u.Model != "" || u.Effort != "" {
		proposed = &contracts.ProposedSelection{Model: u.Model, Effort: u.Effort}
	}
	if ok && pol.Legacy == contracts.LegacyRunAsPlanned {
		clamped, _ := clampLegacyUnits([]contracts.PlanUnit{u}, s.cfg.PlanModels)
		c := clamped[0]
		// What the clamp dropped or lowered is kept as an ignored proposal.
		if c.Model == u.Model && c.Effort == u.Effort {
			proposed = nil
		}
		return contracts.UnitSelection{
			PolicyVersion: version, Model: c.Model, Effort: c.Effort, Delegation: pol.Delegation, Status: contracts.SelectionLegacy,
		}, c, proposed
	}
	u.Model, u.Effort, u.Complexity = "", "", ""
	return contracts.UnitSelection{
		PolicyVersion: version, Delegation: pol.Delegation, Status: contracts.SelectionUnscored,
		Problems: []string{"the plan predates the selection policy: score the unit"},
	}, u, proposed
}

// legacyViews are the selections a plan version that predates the policy
// would get. Nothing is stored until a person scores one of its units
// (materializeLegacy).
func (s *Service) legacyViews(ctx context.Context, plan db.GetPlanVersionRow) ([]contracts.UnitSelectionView, error) {
	pol, version, ok, err := activePolicy(ctx, s.q())
	if err != nil {
		return nil, err
	}
	units := planUnits(plan.Units)
	out := make([]contracts.UnitSelectionView, 0, len(units))
	for i, u := range units {
		sel, _, proposed := s.legacyUnit(u, pol, version, ok)
		out = append(out, contracts.UnitSelectionView{
			UnitID: u.ID, PlanVersion: int(plan.Version), Position: i, Selection: sel, ProposedIgnored: proposed,
		})
	}
	return out, nil
}

// PlanUnitSelections returns the selections of a plan version.
func (s *Service) PlanUnitSelections(ctx context.Context, ideaID string, version int) (contracts.UnitSelectionsResponse, error) {
	plan, err := s.q().GetPlanVersion(ctx, db.GetPlanVersionParams{IdeaID: ideaID, Version: int32(version)})
	if err != nil {
		return contracts.UnitSelectionsResponse{}, mapNotFound(err)
	}
	if plan.SelectionPolicyVersion == nil {
		return s.legacySelections(ctx, db.GetPlanVersionRow(plan))
	}
	return s.selectionsOf(ctx, ideaID, version)
}

func (s *Service) legacySelections(ctx context.Context, plan db.GetPlanVersionRow) (contracts.UnitSelectionsResponse, error) {
	views, err := s.legacyViews(ctx, plan)
	return contracts.UnitSelectionsResponse{PlanVersion: int(plan.Version), Units: views}, err
}

func (s *Service) selectionsOf(ctx context.Context, ideaID string, version int) (contracts.UnitSelectionsResponse, error) {
	units, err := s.UnitSelections(ctx, ideaID, version)
	if err != nil {
		return contracts.UnitSelectionsResponse{}, err
	}
	return contracts.UnitSelectionsResponse{PlanVersion: version, Units: units}, nil
}

// EditUnitScores corrects scores of a unit of the latest plan version, with a
// mandatory reason. The server recalculates the selection with the active
// policy (assigned model, effort, budget, checks and status) and audits the
// change; an exception decision does not survive a recalculation, because the
// band it was compared with may have changed. The planner's own assessment is
// kept as delivered.
func (s *Service) EditUnitScores(ctx context.Context, ideaID string, version int, unitID string, req contracts.EditUnitScoresRequest) (contracts.UnitSelectionView, error) {
	reason, author := strings.TrimSpace(req.Reason), strings.TrimSpace(req.Author)
	switch {
	case reason == "":
		return contracts.UnitSelectionView{}, invalidf("a reason is required to change the scores")
	case len(reason) > maxSelectionTextLength:
		return contracts.UnitSelectionView{}, invalidf("the reason is longer than %d characters", maxSelectionTextLength)
	case author == "":
		return contracts.UnitSelectionView{}, invalidf("an author is required to change the scores")
	case len(req.Scores) == 0 && req.Risk == nil:
		return contracts.UnitSelectionView{}, invalidf("no scores or risk to change")
	}
	seen := map[string]bool{}
	for _, c := range req.Scores {
		if !slices.Contains(contracts.ScoreFactors, c.Factor) {
			return contracts.UnitSelectionView{}, invalidf("unknown factor %q (one of %s)", c.Factor, strings.Join(contracts.ScoreFactors, ", "))
		}
		if c.Points < 0 || c.Points > contracts.MaxScorePerFactor {
			return contracts.UnitSelectionView{}, invalidf("%s: %d is out of 0..%d", c.Factor, c.Points, contracts.MaxScorePerFactor)
		}
		if seen[c.Factor] {
			return contracts.UnitSelectionView{}, invalidf("factor %q repeated", c.Factor)
		}
		seen[c.Factor] = true
	}
	if req.Risk != nil {
		r := *req.Risk
		for _, f := range []*string{&r.Level, &r.Reason, &r.Environment, &r.Permissions, &r.DataClass, &r.Reversibility, &r.ImpactScope} {
			*f = strings.TrimSpace(*f)
			if len(*f) > maxSelectionTextLength {
				return contracts.UnitSelectionView{}, invalidf("a risk field is longer than %d characters", maxSelectionTextLength)
			}
		}
		req.Risk = &r
	}
	var out contracts.UnitSelectionView
	err := s.tx(ctx, func(q *db.Queries) error {
		plan, row, sel, err := s.lockSelection(ctx, q, ideaID, version, unitID, true)
		if err != nil {
			return err
		}
		pol, polVersion, err := planPolicy(ctx, q, plan)
		if err != nil {
			return err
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
		if len(edits) == 0 && !riskChanged {
			return conflictf("the scores already have those points")
		}
		a := contracts.UnitAssessment{Scores: scores, Risk: risk}
		if sel.Exception != nil {
			req := sel.Exception.Request
			a.ExceptionRequest = &req
		}
		next := policy.Select(a, pol)
		next.PolicyVersion = polVersion
		next.Edits = append(slices.Clone(sel.Edits), edits...)
		before := map[string]any{"status": sel.Status, "total": sel.Total, "model": sel.Model, "effort": sel.Effort, "policy_version": sel.PolicyVersion}
		after := map[string]any{"status": next.Status, "total": next.Total, "model": next.Model, "effort": next.Effort, "policy_version": next.PolicyVersion}
		if sel.Exception != nil && sel.Exception.Decision != nil && (next.Exception == nil || next.Exception.Decision == nil) {
			before["exception_decision"] = sel.Exception.Decision
		}
		payload, _ := json.Marshal(map[string]any{"edits": edits, "before": before, "after": after, "risk_changed": riskChanged})
		out, err = s.saveSelection(ctx, q, plan, row, next, eventScoreEdited, author, reason, payload)
		return err
	})
	return out, err
}

// DecideUnitException approves or rejects the exception request of a unit of
// the latest plan version. The approver is the author; an approved model must
// be one the server allows (the same check that execution makes).
func (s *Service) DecideUnitException(ctx context.Context, ideaID string, version int, unitID string, req contracts.DecideUnitExceptionRequest) (contracts.UnitSelectionView, error) {
	reason, author := strings.TrimSpace(req.Reason), strings.TrimSpace(req.Author)
	switch {
	case author == "":
		return contracts.UnitSelectionView{}, invalidf("an approver is required to decide an exception")
	case !req.Approved && reason == "":
		return contracts.UnitSelectionView{}, invalidf("a reason is required to reject an exception")
	case len(reason) > maxSelectionTextLength:
		return contracts.UnitSelectionView{}, invalidf("the reason is longer than %d characters", maxSelectionTextLength)
	}
	var out contracts.UnitSelectionView
	err := s.tx(ctx, func(q *db.Queries) error {
		plan, row, sel, err := s.lockSelection(ctx, q, ideaID, version, unitID, false)
		if err != nil {
			return err
		}
		if sel.Status != contracts.SelectionExceptionPending || sel.Exception == nil {
			return conflictf("unit %s has no pending exception (status %s)", unitID, sel.Status)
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
		payload, _ := json.Marshal(map[string]any{
			"approved": d.Approved, "request": sel.Exception.Request,
			"model": next.Model, "effort": next.Effort, "status": next.Status,
		})
		out, err = s.saveSelection(ctx, q, plan, row, next, eventExceptionDecided, author, reason, payload)
		return err
	})
	return out, err
}

// lockSelection locks the idea and loads the stored selection of a unit of
// the latest plan version, which must still be open for changes.
//
// With materialize, a plan version that predates the policy (no selection
// rows) gets an unscored selection for each of its units first, and the
// plan version is marked as assessed with the active policy: from then on
// it follows the rules of the policy, not the legacy ones.
func (s *Service) lockSelection(ctx context.Context, q *db.Queries, ideaID string, version int, unitID string, materialize bool) (db.GetPlanVersionRow, db.UnitSelection, contracts.UnitSelection, error) {
	var none contracts.UnitSelection
	idea, err := lockIdea(ctx, q, ideaID)
	if err != nil {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, err
	}
	if err := checkOpen(idea); err != nil {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, err
	}
	latest, err := latestPlan(ctx, q, ideaID)
	if err != nil {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, err
	}
	if latest == nil {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, fmt.Errorf("%w: idea %s has no plan", ErrNotFound, ideaID)
	}
	if int(latest.Version) != version {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, conflictf("only the latest plan version (v%d) can be changed", latest.Version)
	}
	if !materialize && latest.SelectionPolicyVersion == nil {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, conflictf("plan v%d predates the selection policy: score the unit first", version)
	}
	if materialize && latest.SelectionPolicyVersion == nil {
		if !slices.ContainsFunc(planUnits(latest.Units), func(u contracts.PlanUnit) bool { return u.ID == unitID }) {
			return db.GetPlanVersionRow{}, db.UnitSelection{}, none, ErrNotFound
		}
		if err := s.materializeLegacy(ctx, q, *latest, unitID); err != nil {
			return db.GetPlanVersionRow{}, db.UnitSelection{}, none, err
		}
		if latest, err = latestPlan(ctx, q, ideaID); err != nil {
			return db.GetPlanVersionRow{}, db.UnitSelection{}, none, err
		}
	}
	row, err := q.GetUnitSelection(ctx, db.GetUnitSelectionParams{IdeaID: ideaID, PlanVersion: int32(version), UnitID: unitID})
	if err != nil {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, mapNotFound(err)
	}
	var sel contracts.UnitSelection
	if err := json.Unmarshal(row.Selection, &sel); err != nil {
		return db.GetPlanVersionRow{}, db.UnitSelection{}, none, fmt.Errorf("selection of unit %s: %w", unitID, err)
	}
	return *latest, row, sel, nil
}

// saveSelection stores the new selection of a unit, mirrors the model,
// effort and complexity in the unit of the plan (the copy execution reads)
// and audits the change.
func (s *Service) saveSelection(ctx context.Context, q *db.Queries, plan db.GetPlanVersionRow, row db.UnitSelection, next contracts.UnitSelection, kind, author, reason string, payload json.RawMessage) (contracts.UnitSelectionView, error) {
	now := s.now()
	raw, err := json.Marshal(next)
	if err != nil {
		return contracts.UnitSelectionView{}, err
	}
	if err := q.UpdateUnitSelection(ctx, db.UpdateUnitSelectionParams{
		IdeaID: row.IdeaID, PlanVersion: row.PlanVersion, UnitID: row.UnitID,
		Selection: raw, Status: next.Status, PolicyVersion: int32(next.PolicyVersion), UpdatedAt: now,
	}); err != nil {
		return contracts.UnitSelectionView{}, err
	}
	if err := q.InsertUnitSelectionEvent(ctx, db.InsertUnitSelectionEventParams{
		IdeaID: row.IdeaID, PlanVersion: row.PlanVersion, UnitID: row.UnitID, Kind: kind,
		Author: author, Reason: reason, Payload: payload, CreatedAt: now,
	}); err != nil {
		return contracts.UnitSelectionView{}, err
	}
	units := planUnits(plan.Units)
	for i := range units {
		if units[i].ID != row.UnitID {
			continue
		}
		units[i].Model, units[i].Effort, units[i].Complexity = "", "", ""
		if scored(next.Status) {
			units[i].Complexity = policy.DeriveComplexity(next.Total)
		}
		if next.Status == contracts.SelectionReady {
			units[i].Model, units[i].Effort = next.Model, next.Effort
		}
	}
	rawUnits, err := json.Marshal(units)
	if err != nil {
		return contracts.UnitSelectionView{}, err
	}
	if err := q.UpdatePlanVersionUnits(ctx, db.UpdatePlanVersionUnitsParams{IdeaID: row.IdeaID, Version: row.PlanVersion, Units: rawUnits}); err != nil {
		return contracts.UnitSelectionView{}, err
	}
	view := contracts.UnitSelectionView{UnitID: row.UnitID, PlanVersion: int(row.PlanVersion), Position: int(row.Position), Selection: next, UpdatedAt: now}
	if len(row.Assessment) > 0 {
		view.Assessment = &contracts.UnitAssessment{}
		if err := json.Unmarshal(row.Assessment, view.Assessment); err != nil {
			return contracts.UnitSelectionView{}, err
		}
	}
	if len(row.ProposedIgnored) > 0 {
		view.ProposedIgnored = &contracts.ProposedSelection{}
		if err := json.Unmarshal(row.ProposedIgnored, view.ProposedIgnored); err != nil {
			return contracts.UnitSelectionView{}, err
		}
	}
	return view, nil
}

// planPolicy returns the policy version the plan version was assessed with:
// the edits of a plan keep that version (publishing a newer one changes
// nothing until the plan is assessed again), so all its units share it.
func planPolicy(ctx context.Context, q *db.Queries, plan db.GetPlanVersionRow) (contracts.SelectionPolicy, int, error) {
	var pol contracts.SelectionPolicy
	if plan.SelectionPolicyVersion == nil || *plan.SelectionPolicyVersion == 0 {
		return pol, 0, conflictf("plan v%d was assessed without a selection policy: plan again", plan.Version)
	}
	v, err := q.GetSelectionPolicyVersion(ctx, *plan.SelectionPolicyVersion)
	if err != nil {
		return pol, 0, mapNotFound(err)
	}
	if err := json.Unmarshal(v.PolicyJson, &pol); err != nil {
		return pol, 0, fmt.Errorf("selection policy %d: %w", v.Version, err)
	}
	return pol, int(v.Version), nil
}

// materializeLegacy stores an unscored selection for every unit of a plan
// version that predates the policy and marks it as assessed with the active
// policy. The model and effort the old plan carried are kept apart as
// ignored proposals and cleared from the units, which the policy assigns.
//
// With legacy: run_as_planned the other units keep running as planned
// (status legacy, see legacyUnit); the unit being scored always starts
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
	planned := planUnits(plan.Units)
	sels := make([]unitSelection, 0, len(planned))
	for _, u := range planned {
		us := unitSelection{}
		if u.ID == target {
			us.selection, us.unit, us.proposed = s.legacyUnit(contracts.PlanUnit{ID: u.ID, Title: u.Title, Goal: u.Goal, ScopeMarkdown: u.ScopeMarkdown, Model: u.Model, Effort: u.Effort}, contracts.SelectionPolicy{}, version, false)
			us.unit.Complexity, us.unit.ComplexityReason, us.unit.Assessment = "", "", nil
		} else {
			us.selection, us.unit, us.proposed = s.legacyUnit(u, pol, version, true)
		}
		sels = append(sels, us)
	}
	units := make([]contracts.PlanUnit, 0, len(sels))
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
		if err := q.InsertUnitSelection(ctx, db.InsertUnitSelectionParams{
			IdeaID: plan.IdeaID, PlanVersion: plan.Version, UnitID: us.unit.ID, Position: int32(i),
			Selection: selRaw, Status: us.selection.Status, PolicyVersion: int32(version), ProposedIgnored: proposedRaw, CreatedAt: now,
		}); err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"status": us.selection.Status, "policy_version": version, "proposed_ignored": us.proposed, "legacy_plan": true})
		if err := q.InsertUnitSelectionEvent(ctx, db.InsertUnitSelectionEventParams{
			IdeaID: plan.IdeaID, PlanVersion: plan.Version, UnitID: us.unit.ID, Kind: "assessed", Author: "server",
			Reason: "plan that predates the selection policy", Payload: payload, CreatedAt: now,
		}); err != nil {
			return err
		}
		units = append(units, us.unit)
	}
	raw, err := json.Marshal(units)
	if err != nil {
		return err
	}
	if err := q.UpdatePlanVersionUnits(ctx, db.UpdatePlanVersionUnitsParams{IdeaID: plan.IdeaID, Version: plan.Version, Units: raw}); err != nil {
		return err
	}
	v := int32(version)
	return q.SetPlanSelectionPolicyVersion(ctx, db.SetPlanSelectionPolicyVersionParams{IdeaID: plan.IdeaID, Version: plan.Version, SelectionPolicyVersion: &v})
}
