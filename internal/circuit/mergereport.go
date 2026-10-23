package circuit

import (
	"context"
	"slices"
	"strings"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// Every publication of a unit has a merge report, from the moment it
// starts: provisional while it runs or waits for a person, final and
// immutable once it ended (published or no_changes). The report is built here, from the state of the task only:
// the tips, the candidate and, for every check the publish_unit gate
// demands, whether it ran on the candidate, was reused from an identical
// tree or was skipped by urgency. The platform stores and renders it
// (Publications.RecordMergeReport). So does every integration operation of
// the idea, from its candidate on: final once it ended integrated, without
// changes, stale, failed or cancelled.

// PublicationReport is the merge report of an operation as the circuit
// hands it over: the operation is OperationID (the publication of a unit,
// or an integration) of the task ExecutionID, on the branch of the idea
// StoryBranchID. A report that is not Final replaces the provisional one of
// the same operation.
type PublicationReport struct {
	StoryBranchID string
	StoryID       string
	ExecutionID   string
	OperationID   string
	Final         bool
	Content       contracts.MergeReportContent
}

// publicationReport builds the report of the publication of the current
// unit, which must have started. outcome says where it stands or how it
// ended; for a final report that published, the idea is left at the
// candidate.
func (t *execution) publicationReport(outcome, reason string, final bool) PublicationReport {
	u, p := t.pubTask(), t.publication()
	c := contracts.MergeReportContent{
		Version: contracts.MergeReportVersion, Operation: contracts.MergeOpPublishTask, OperationID: p.OperationID,
		Outcome: outcome, Reason: reason, Attempts: p.Preparations,
		StoryID: t.req.StoryID, ExecutionID: t.view.ID, StoryBranch: t.view.Branch, LocalOnly: true,
		Task: &contracts.MergeReportTask{ID: u.ID, Title: taskTitle(*u), Branch: p.SourceBranch},
		SHAs: contracts.MergeReportSHAs{StoryBase: t.view.StoryBaseSHA, StoryTipBefore: p.ExpectedTip, SourceTip: p.SourceTip,
			PrivateRef: p.PrivateRef, Candidate: p.Candidate, CandidateTree: p.CandidateTree},
		Checks: t.publicationChecks(),
	}
	if m := t.merging(); m != nil {
		c.Task = &contracts.MergeReportTask{ID: m.ID, Title: parentTitle(m), Branch: p.SourceBranch}
	}
	pt := t.currentParent()
	if m := t.merging(); m != nil {
		pt = nil
	}
	switch {
	case pt != nil:
		// A Subtask goes into the branch of its Task: the story does not move.
		c.IntoBranch = pt.Branch
		c.SHAs.StoryTipBefore, c.SHAs.BranchTipBefore = t.storyTip(), p.ExpectedTip
		if !final {
			c.Phase = p.Phase
		} else {
			c.SHAs.StoryTipAfter, c.SHAs.BranchTipAfter = t.storyTip(), p.ExpectedTip
			if outcome == contracts.MergeOutcomePublished {
				c.SHAs.BranchTipAfter, c.SHAs.Commit = p.Candidate, p.Candidate
			}
		}
	case !final:
		c.Phase = p.Phase
	default:
		c.SHAs.StoryTipAfter = t.storyTip()
		if outcome == contracts.MergeOutcomePublished {
			c.SHAs.StoryTipAfter, c.SHAs.Commit = p.Candidate, p.Candidate
		}
	}
	if t.view.UrgentSkipPublishChecks {
		c.Urgency = &contracts.MergeReportUrgency{Enabled: true, By: t.view.UrgentSkipBy, At: t.view.UrgentSkipAt}
	}
	return PublicationReport{StoryBranchID: t.view.StoryBranchID, StoryID: t.req.StoryID, ExecutionID: t.view.ID, OperationID: p.OperationID, Final: final, Content: c}
}

// publicationChecks is how each check the publish_unit gate demands was
// settled on the candidate of the current unit, in the order of the gate;
// none while there is no candidate.
func (t *execution) publicationChecks() []contracts.MergeReportCheck {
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
func (t *execution) settledCheck(r workflowdef.CheckView, cand workflowdef.Candidate) contracts.MergeReportCheck {
	m := contracts.MergeReportCheck{ID: r.ID, Type: r.Type, Scope: r.Scope, Status: contracts.CheckPending, Mode: contracts.CheckModePending}
	e, ok := workflowdef.FindEvidence(t.view.Checks, r.ID, r.Scope, cand.Unit)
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
			if ev.Kind == contracts.EventGate && ev.Reason == contracts.ReasonTreeIdentical && ev.CheckID == r.ID && ev.Task == e.Task && ev.NewCommit == cand.Commit {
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
func (c *Circuit) reportPublication(ctx context.Context, t *execution, outcome, reason string, final bool) error {
	u, p := t.pubTask(), t.publication()
	if c.publications == nil || u == nil || p == nil || p.OperationID == "" {
		return nil
	}
	id, err := c.publications.RecordMergeReport(ctx, t.publicationReport(outcome, reason, final))
	if err == nil {
		if m := t.merging(); m != nil {
			m.MergeReportID = id
		} else {
			u.MergeReportID = id
		}
	}
	return err
}

// integrationReport builds the report of the integration operation of the
// idea of t: where it stands (outcome), the tips of the idea and of the
// target, the candidate, the conflicts and, for every check the integration
// gate demands, how it was settled on the candidate. Only the final report
// of an operation that integrated says that the target changed.
func (t *execution) integrationReport(outcome string, final bool) PublicationReport {
	in := t.view.StoryIntegration
	reason := strings.TrimSpace(in.Reason)
	if d := strings.TrimSpace(in.Diagnostics); d != "" {
		reason = strings.TrimSpace(reason + "\n\n" + d)
	}
	c := contracts.MergeReportContent{
		Version: contracts.MergeReportVersion, Operation: contracts.MergeOpIntegration, OperationID: in.OperationID,
		Outcome: outcome, Reason: reason, Attempts: in.Publications,
		StoryID: t.req.StoryID, ExecutionID: t.view.ID, StoryBranch: t.view.Branch, Target: in.Target, LocalOnly: true,
		TargetModified: final && outcome == contracts.MergeOutcomeIntegrated,
		SHAs: contracts.MergeReportSHAs{StoryBase: t.view.StoryBaseSHA, StoryTipBefore: in.StoryTip, TargetTipBefore: in.TargetTip, MergeBase: in.MergeBase,
			Candidate: in.Candidate, CandidateTree: in.CandidateTree},
		Checks:     t.integrationChecks(),
		Conflicts:  slices.Clone(in.Conflicts),
		Resolution: cloneResolution(in.Resolution),
		Cleaned:    slices.Clone(in.Cleaned),
		Warnings:   slices.Clone(in.Warnings),
	}
	if o := in.Override; o != nil {
		copied := *o
		copied.Checks = slices.Clone(o.Checks)
		c.Override = &copied
	}
	if !final {
		c.Phase = in.Status
	} else {
		c.SHAs.StoryTipAfter = in.StoryTip
		if c.TargetModified {
			c.SHAs.TargetTipAfter, c.SHAs.Commit = in.Result, in.Result
		}
	}
	return PublicationReport{StoryBranchID: t.view.StoryBranchID, StoryID: t.req.StoryID, ExecutionID: t.view.ID, OperationID: in.OperationID, Final: final, Content: c}
}

// integrationChecks is how each check the integration gate demands was
// settled on the candidate, in the order of the gate; none while there is
// no candidate.
func (t *execution) integrationChecks() []contracts.MergeReportCheck {
	cand := t.integrationCandidate()
	if cand.Commit == "" {
		return nil
	}
	var out []contracts.MergeReportCheck
	for _, r := range t.integrationDemand().Checks {
		out = append(out, t.settledCheck(r, cand))
	}
	return out
}
