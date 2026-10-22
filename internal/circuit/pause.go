package circuit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// ErrConflict is a response to a request the task is not in a state to
// accept: a response to a task that is not waiting for a person, an
// integration of an idea that is not ready or has another one in flight.
var ErrConflict = errors.New("circuit: conflict")

// feedbackFromHuman marks the agent execution that resumes a session with the
// response of a person.
const feedbackFromHuman = "human"

// pause stops the task until a person responds: nothing of it is queued
// meanwhile, so the runners go on with other tasks. The step that paused
// keeps its status (running for an agent that asked or a human step, failed
// for a limit).
func (t *execution) pause(p contracts.ExecutionPause) {
	p.Stage = t.view.Flow.Stage
	if u := t.task(); u != nil {
		p.Task = u.ID
	}
	p.CreatedAt = t.view.UpdatedAt // the time of the transition
	t.view.Status = contracts.ExecutionWaitingHuman
	t.view.BlockedReason = taskPrefix(t) + p.Message
	t.view.Pause = &p
	if u := t.task(); u != nil {
		u.Status = contracts.TaskWaiting
	}
}

// askHuman pauses the task on the questions or the redesign request of an
// agent step. Commit is where the agent stopped: its session resumes there.
func (t *execution) askHuman(step workflowdef.Step, out contracts.AgentOutput) {
	p := contracts.ExecutionPause{Reason: contracts.PauseQuestions, StepID: step.ID, Commit: out.Commit}
	n := out.NeedsHuman
	if n != nil && n.Redesign != nil {
		p.Reason, p.Redesign = contracts.PauseRedesign, n.Redesign
		p.Message = fmt.Sprintf("%s requests a redesign: %s", step.ID, n.Redesign.Reason)
	} else {
		if n != nil {
			p.Questions = n.Questions
		}
		p.Message = fmt.Sprintf("%s asks %d question(s)", step.ID, len(p.Questions))
	}
	t.pause(p)
}

// Respond applies the response of a person to a task waiting for one:
// answers to questions or the rejection of a redesign resume the session of
// the agent that asked (on the runner that holds it), an approval passes a
// human step, a retry gives the step out of corrections a new budget, and a
// stop ends the task as blocked.
func (c *Circuit) Respond(ctx context.Context, id string, resp contracts.ExecutionHumanResponse) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	if t.view.Status == contracts.ExecutionAwaitingPlan {
		return c.awaitingPlanResponse(ctx, t, resp)
	}
	if t.view.Status != contracts.ExecutionWaitingHuman || t.view.Pause == nil {
		return contracts.ExecutionView{}, fmt.Errorf("%w: task %s is not waiting for a person (%s)", ErrConflict, id, t.view.Status)
	}
	p := *t.view.Pause
	if err := checkResponse(p, &resp); err != nil {
		return contracts.ExecutionView{}, err
	}
	if err := t.checkBudgetResponse(p, resp); err != nil {
		return contracts.ExecutionView{}, err
	}
	if p.Budget != nil && p.Budget.Failure != nil && resp.Decision == contracts.DecisionRetry {
		// The extension recovers the failed run: it must still be recoverable.
		if _, _, err := c.budgetRecovery(ctx, t, p); err != nil {
			return contracts.ExecutionView{}, err
		}
	}
	step, ok := t.flow.stepOK(p.StepID)
	if !ok {
		return contracts.ExecutionView{}, fmt.Errorf("%w: step %q is not in the flow of the task", ErrConflict, p.StepID)
	}
	if resp.Decision == contracts.DecisionContinue {
		if err := t.checkContinue(); err != nil {
			return contracts.ExecutionView{}, err
		}
	}
	now := c.clock()
	t.view.UpdatedAt = now
	p.Response, p.RespondedAt = &resp, &now
	t.view.PauseHistory = append(t.view.PauseHistory, p)
	t.view.Pause, t.view.BlockedReason = nil, ""
	err := c.resume(ctx, t, step, p, resp)
	if serr := c.save(ctx, t); err == nil {
		err = serr
	}
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// stepOK finds a step of the flow; false also without a flow.
func (f *flowRun) stepOK(id string) (workflowdef.Step, bool) {
	if f == nil {
		return workflowdef.Step{}, false
	}
	return f.step(id)
}

// checkResponse validates a response against the pause and normalizes its
// decision.
func checkResponse(p contracts.ExecutionPause, resp *contracts.ExecutionHumanResponse) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
	}
	resp.Decision = strings.ToLower(strings.TrimSpace(resp.Decision))
	resp.Note = strings.TrimSpace(resp.Note)
	if resp.Decision != "" && len(resp.Answers) > 0 {
		return invalid("answers and a decision are exclusive")
	}
	if resp.Decision == contracts.DecisionStop {
		return nil
	}
	valid := map[string][]string{
		contracts.PauseRedesign: {contracts.DecisionReject, contracts.DecisionContinue, contracts.DecisionRestart},
		contracts.PauseGate:     {contracts.DecisionApprove},
		contracts.PauseLimit:    {contracts.DecisionRetry},
	}
	if p.Reason != contracts.PauseQuestions {
		if !slices.Contains(valid[p.Reason], resp.Decision) {
			return invalid("a %s pause takes the decision \"%s\" or %q", p.Reason, strings.Join(valid[p.Reason], `", "`), contracts.DecisionStop)
		}
		return nil
	}
	if resp.Decision != "" {
		return invalid("questions take answers, or the decision %q", contracts.DecisionStop)
	}
	if len(resp.Answers) != len(p.Questions) {
		return invalid("%d answers for %d questions", len(resp.Answers), len(p.Questions))
	}
	for i, a := range resp.Answers {
		if strings.TrimSpace(a) == "" {
			return invalid("answer %d is empty", i+1)
		}
	}
	if len(p.Questions) == 0 && resp.Note == "" {
		return invalid("the agent asked no explicit question: write a note")
	}
	return nil
}

// resume applies a valid response to the task paused at step.
func (c *Circuit) resume(ctx context.Context, t *execution, step workflowdef.Step, p contracts.ExecutionPause, resp contracts.ExecutionHumanResponse) error {
	st := t.flowStep(step.ID)
	if resp.Decision == contracts.DecisionStop {
		st.Status = string(workflowdef.StepFailed)
		t.view.Status = contracts.ExecutionBlockedHumanStep
		if p.Reason == contracts.PauseLimit {
			t.view.Status = contracts.ExecutionBlockedCorrectionLimit
		}
		t.view.BlockedReason = taskPrefix(t) + fmt.Sprintf("stopped by a person at %s (%s)", step.ID, p.Message)
		if resp.Note != "" {
			t.view.BlockedReason += ": " + resp.Note
		}
		t.failTask()
		return nil
	}
	if redesignDecision(resp.Decision) {
		t.awaitPlan(resp.Decision)
		return nil
	}
	switch p.Reason {
	case contracts.PauseQuestions, contracts.PauseRedesign:
		fb := feedback{from: feedbackFromHuman, testedCommit: p.Commit}
		if p.Reason == contracts.PauseQuestions {
			fb.answers = answersText(p.Questions, resp)
		} else {
			fb.decision = rejectionText(p.Redesign, resp.Note)
		}
		st.Status, st.Runs = string(workflowdef.StepRunning), st.Runs+1
		t.view.Status = contracts.ExecutionImplementing
		if u := t.task(); u != nil {
			u.Status = contracts.TaskImplementing
		}
		return c.enqueueAgent(ctx, t, step, &fb)
	case contracts.PauseGate:
		// Approved on the head: a change of the code opens it again.
		t.stepDone(step)
		return c.advance(ctx, t)
	case contracts.PauseLimit:
		if p.Budget != nil {
			// The budget of the unit was extended: what it held back runs.
			return c.resumeBudget(ctx, t, step, p, resp)
		}
		if p.FeedbackTo != "" {
			// A new budget of corrections (and passes) for the unit (or
			// the final stage), and the correction that was not sent.
			for i := range t.view.Flow.Steps {
				if s := &t.view.Flow.Steps[i]; s.Stage == t.view.Flow.Stage {
					s.Feedbacks, s.Passes = 0, 0
				}
			}
			return c.sendFeedback(ctx, t, step, p.FeedbackTo, maxFeedbacks(step), feedback{
				testedCommit: p.TestedCommit, diagnostics: p.Diagnostics, findings: p.Findings,
				humanNote: resp.Note,
			})
		}
		// A step out of attempts (failed) runs again with all of them; one
		// out of passes gets a new budget of them, and the checks its last
		// change reopened run.
		if st.Status == string(workflowdef.StepFailed) {
			st.Status, st.Runs = string(workflowdef.StepPending), 0
		}
		st.Passes = 0
		return c.advance(ctx, t)
	}
	return fmt.Errorf("circuit: unknown pause reason %q", p.Reason)
}

// answersText renders the answers of a person for the agent that asked.
func answersText(questions []string, resp contracts.ExecutionHumanResponse) string {
	var b strings.Builder
	if len(questions) > 0 {
		b.WriteString("The person answered your questions:\n\n")
		for i, q := range questions {
			fmt.Fprintf(&b, "%d. %s\n   Answer: %s\n", i+1, strings.TrimSpace(q), strings.TrimSpace(resp.Answers[i]))
		}
	}
	if resp.Note != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("Note from the person: " + resp.Note + "\n")
	}
	return b.String()
}

// rejectionText renders the rejection of a redesign request.
func rejectionText(r *contracts.RedesignRequest, note string) string {
	var b strings.Builder
	b.WriteString("The person rejected your redesign request")
	if r != nil && r.Reason != "" {
		fmt.Fprintf(&b, " (%s)", strings.TrimSpace(r.Reason))
	}
	b.WriteString(". Go on with the plan as it is written.\n")
	if note != "" {
		b.WriteString("Note from the person: " + note + "\n")
	}
	return b.String()
}

// pauseResolution stops the resolution for a person, with why (and the
// questions of the agent): nothing of it runs meanwhile, and the lease of
// the branch of the idea is given back.
func (c *Circuit) pauseResolution(ctx context.Context, t *execution, reason, message string, questions []string) {
	in := t.view.StoryIntegration
	in.Resolution.Pause = &contracts.IntegrationPause{Reason: reason, Message: message, Questions: questions, CreatedAt: c.clock()}
	in.Status, in.Reason = contracts.IntegrationOpResolving, message
	c.integrationEvent(t, contracts.ReasonResolutionPaused, in.TargetTip, in.Candidate)
	c.releaseIntegrationLease(ctx, t, in.OperationID)
	if err := c.recordIntegration(ctx, t); err != nil {
		in.Reason = strings.TrimSpace(in.Reason + " (the platform could not record it: " + err.Error() + ")")
	}
	c.reportIntegration(ctx, t)
}

// RespondIntegration applies the decision of a person to the paused
// resolution of the conflicts of the integration operation op of the idea of
// the task id: retry runs the resolver again with a new budget, with the
// note and answers as decisions it must follow (binary conflicts and
// questions need one); approve accepts the committed resolution without the
// adversarial review the flow cannot run, and the gate checks the rest;
// accept_attempt takes the resolution of an attempt as the
// candidate in any pause (see acceptableAttempt and acceptAttempt). adopt_manual takes the merge
// a person resolved and pushed (see adoptManual). To
// give up, the integration is cancelled. It fails with ErrConflict when the
// resolution is not waiting for a person, and with ErrInvalid for a
// decision that does not fit the pause.
func (c *Circuit) RespondIntegration(ctx context.Context, id, op string, resp contracts.IntegrationResponse) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	in, err := t.currentIntegration(op)
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	r := in.Resolution
	if in.Status != contracts.IntegrationOpResolving || r == nil || r.Pause == nil {
		return contracts.ExecutionView{}, fmt.Errorf("%w: the integration %s is %s: its resolution is not waiting for a person", ErrConflict, op, in.Status)
	}
	resp.Decision, resp.Note, resp.By = strings.ToLower(strings.TrimSpace(resp.Decision)), strings.TrimSpace(resp.Note), strings.TrimSpace(resp.By)
	if resp.By == "" {
		resp.By = "una persona"
	}
	var answers []string
	for _, a := range resp.Answers {
		if a = strings.TrimSpace(a); a != "" {
			answers = append(answers, a)
		}
	}
	resp.Answers = answers
	pause := *r.Pause
	var accepted *contracts.ResolutionAttempt
	switch resp.Decision {
	case contracts.ResolutionRetry:
		if (pause.Reason == contracts.ResolutionPauseBinary || pause.Reason == contracts.ResolutionPauseAmbiguous) && resp.Note == "" && len(resp.Answers) == 0 {
			return contracts.ExecutionView{}, fmt.Errorf("%w: a retry of a resolution paused for %s needs a note or answers that say how to resolve it", ErrInvalid, pause.Reason)
		}
	case contracts.ResolutionApprove:
		if (pause.Reason != contracts.ResolutionPauseNoReview && pause.Reason != contracts.ResolutionPauseFindings) || !t.resolvedCandidate() {
			return contracts.ExecutionView{}, fmt.Errorf("%w: only a committed resolution that the flow cannot review, or whose review has findings, is approved by a person", ErrInvalid)
		}
	case contracts.ResolutionAcceptAttempt:
		var aerr error
		if accepted, aerr = acceptableAttempt(r, resp.Attempt); aerr != nil {
			return contracts.ExecutionView{}, fmt.Errorf("%w: %v", ErrInvalid, aerr)
		}
		resp.Attempt = accepted.N
	case contracts.ResolutionAdoptManual:
		resp.Commit, resp.Branch = strings.TrimSpace(resp.Commit), strings.TrimSpace(resp.Branch)
		if resp.Commit == "" || resp.Branch == "" {
			return contracts.ExecutionView{}, fmt.Errorf("%w: adopting a manual resolution needs the sha of the merge commit and the branch it was pushed to", ErrInvalid)
		}
	default:
		return contracts.ExecutionView{}, fmt.Errorf("%w: unknown decision %q (want %s, %s, %s or %s; cancel the integration to give up)", ErrInvalid, resp.Decision,
			contracts.ResolutionRetry, contracts.ResolutionApprove, contracts.ResolutionAcceptAttempt, contracts.ResolutionAdoptManual)
	}
	now := c.clock()
	r.Decisions = append(r.Decisions, contracts.IntegrationDecision{IntegrationResponse: resp, Reason: pause.Reason, At: now})
	r.Pause, in.Reason = nil, ""
	switch {
	case accepted != nil:
		err = c.acceptAttempt(ctx, t, accepted, pause.Reason)
	case resp.Decision == contracts.ResolutionAdoptManual:
		c.adoptManual(ctx, t, resp, pause)
	case resp.Decision == contracts.ResolutionApprove:
		r.ReviewApproved = true
		err = c.checkResolution(ctx, t)
	default:
		r.Since = len(r.Attempts)
		if t.resolvedCandidate() {
			// The resolution waited for its review: the resolver redoes it.
			c.resolutionRejected(ctx, t, "a person asked for the resolution again", "")
		} else {
			c.resolveNext(ctx, t, "")
		}
	}
	t.view.UpdatedAt = now
	if serr := c.save(ctx, t); err == nil {
		err = serr
	}
	if err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}

// SetUrgentSkip switches the checks of the publish_unit gate off (or on
// again) for the units the task publishes from now on; who and when are
// recorded on the task. Units already published keep the evidence they have.
// Only a task with a branch per idea has such a gate.
func (c *Circuit) SetUrgentSkip(ctx context.Context, id string, enabled bool, by string) (contracts.ExecutionView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.executions[id]
	if !ok {
		return contracts.ExecutionView{}, ErrNotFound
	}
	if contracts.EffectiveLifecycle(t.view.Lifecycle) != contracts.LifecycleStoryBranchV1 {
		return contracts.ExecutionView{}, fmt.Errorf("%w: urgent_skip_publish_checks requires the %s lifecycle", ErrInvalid, contracts.LifecycleStoryBranchV1)
	}
	if t.view.UrgentSkipPublishChecks == enabled {
		return c.viewLocked(ctx, t), nil
	}
	now := c.clock()
	t.view.UrgentSkipPublishChecks, t.view.UpdatedAt = enabled, now
	if enabled {
		t.view.UrgentSkipBy, t.view.UrgentSkipAt = by, &now
	} else {
		t.view.UrgentSkipBy, t.view.UrgentSkipAt = "", nil
	}
	if err := c.save(ctx, t); err != nil {
		return contracts.ExecutionView{}, err
	}
	return c.viewLocked(ctx, t), nil
}
