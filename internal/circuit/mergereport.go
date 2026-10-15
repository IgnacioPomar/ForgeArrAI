package circuit

import (
	"context"

	"dor/internal/workflow"
	"dor/pkg/contracts"
)

// Every publication of a unit has a merge report, from the moment it
// starts: provisional while it runs or waits for a person, final and
// immutable once it ended (published or no_changes). The report is built here, from the state of the task only:
// the tips, the candidate and, for every check the publish_unit gate
// demands, whether it ran on the candidate, was reused from an identical
// tree or was skipped by urgency. The platform stores and renders it
// (Publications.RecordMergeReport).

// PublicationReport is the merge report of a publication as the circuit
// hands it over: the operation is OperationID of the unit UnitID of the task
// TaskID, on the branch of the idea IdeaBranchID. A report that is not Final
// replaces the provisional one of the same operation.
type PublicationReport struct {
	IdeaBranchID string
	IdeaID       string
	TaskID       string
	OperationID  string
	Final        bool
	Content      contracts.MergeReportContent
}

// publicationReport builds the report of the publication of the current
// unit, which must have started. outcome says where it stands or how it
// ended; for a final report that published, the idea is left at the
// candidate.
func (t *task) publicationReport(outcome, reason string, final bool) PublicationReport {
	u, p := t.pubUnit(), t.publication()
	c := contracts.MergeReportContent{
		Version: contracts.MergeReportVersion, Operation: contracts.MergeOpPublishUnit, OperationID: p.OperationID,
		Outcome: outcome, Reason: reason, Attempts: p.Preparations,
		IdeaID: t.req.IdeaID, TaskID: t.view.ID, IdeaBranch: t.view.Branch, LocalOnly: true,
		Unit: &contracts.MergeReportUnit{ID: u.ID, Title: unitTitle(*u), Branch: p.SourceBranch},
		SHAs: contracts.MergeReportSHAs{IdeaBase: t.view.IdeaBaseSHA, IdeaTipBefore: p.ExpectedTip, SourceTip: p.SourceTip,
			PrivateRef: p.PrivateRef, Candidate: p.Candidate, CandidateTree: p.CandidateTree},
		Checks: t.publicationChecks(),
	}
	if !final {
		c.Phase = p.Phase
	} else {
		c.SHAs.IdeaTipAfter = t.ideaTip()
		if outcome == contracts.MergeOutcomePublished {
			c.SHAs.IdeaTipAfter, c.SHAs.Commit = p.Candidate, p.Candidate
		}
	}
	if t.view.UrgentSkipPublishChecks {
		c.Urgency = &contracts.MergeReportUrgency{Enabled: true, By: t.view.UrgentSkipBy, At: t.view.UrgentSkipAt}
	}
	return PublicationReport{IdeaBranchID: t.view.IdeaBranchID, IdeaID: t.req.IdeaID, TaskID: t.view.ID, OperationID: p.OperationID, Final: final, Content: c}
}

// publicationChecks is how each check the publish_unit gate demands was
// settled on the candidate of the current unit, in the order of the gate;
// none while there is no candidate.
func (t *task) publicationChecks() []contracts.MergeReportCheck {
	cand := t.publishCandidate()
	if cand.Commit == "" {
		return nil
	}
	var out []contracts.MergeReportCheck
	for _, r := range t.publishDemand().Checks {
		out = append(out, t.settledCheck(r, cand))
	}
	return out
}

// settledCheck reads from the ledger how check r stands on the candidate.
// Evidence on another commit is not evidence of the candidate: the check is
// pending.
func (t *task) settledCheck(r workflow.CheckView, cand workflow.Candidate) contracts.MergeReportCheck {
	m := contracts.MergeReportCheck{ID: r.ID, Type: r.Type, Scope: r.Scope, Status: contracts.CheckPending, Mode: contracts.CheckModePending}
	e, ok := workflow.FindEvidence(t.view.Checks, r.ID, r.Scope, cand.Unit)
	if !ok || e.Commit != cand.Commit {
		return m
	}
	m.Status, m.Commit, m.Tree, m.ConfigHash, m.Detail = e.Status, e.Commit, e.TreeSHA, e.ConfigHash, e.Diagnostics
	switch e.Status {
	case contracts.CheckSkipped:
		m.Mode = contracts.CheckModeSkippedUrgent
	case contracts.CheckPassed, contracts.CheckFailed:
		m.Mode = contracts.CheckModeExecuted
		for i := len(t.view.Events) - 1; i >= 0; i-- {
			ev := t.view.Events[i]
			if ev.Kind == contracts.EventGate && ev.Reason == contracts.ReasonTreeIdentical && ev.CheckID == r.ID && ev.Unit == e.Unit && ev.NewCommit == cand.Commit {
				m.Mode, m.SourceCommit = contracts.CheckModeReused, ev.OldCommit
				break
			}
		}
	default:
		m.Mode = contracts.CheckModePending
	}
	return m
}

// reportPublication stores the merge report of the publication of the
// current unit and keeps its id in the unit. A provisional report is a
// record of progress: when it cannot be stored the publication goes on and
// the next report carries the same facts. It is a no-op without a
// publication that started or a platform to record it.
func (c *Circuit) reportPublication(ctx context.Context, t *task, outcome, reason string, final bool) error {
	u, p := t.pubUnit(), t.publication()
	if c.publications == nil || u == nil || p == nil || p.OperationID == "" {
		return nil
	}
	id, err := c.publications.RecordMergeReport(ctx, t.publicationReport(outcome, reason, final))
	if err == nil {
		u.MergeReportID = id
	}
	return err
}
