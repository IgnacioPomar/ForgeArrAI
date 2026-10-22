package planning

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

var (
	planItemSchema   = work.Schema{Required: []string{"outcome", "result", "session_id", "metrics"}, Properties: map[string]string{"outcome": "string", "result": "object", "session_id": "string", "metrics": "object"}}
	reviewItemSchema = work.Schema{Required: []string{"outcome", "result", "metrics"}, Properties: map[string]string{"outcome": "string", "result": "object", "metrics": "object"}}
)

// latestPlan returns the latest plan version, or nil before the first one.
func latestPlan(ctx context.Context, q *db.Queries, storyID string) (*db.GetPlanVersionRow, error) {
	p, err := q.LatestPlanVersion(ctx, storyID)
	if store.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row := db.GetPlanVersionRow(p)
	return &row, nil
}

// checkOpen rejects changes to an idea that reached a terminal status.
func checkOpen(story db.Story) error {
	switch story.Status {
	case contracts.StoryApproved:
		return conflictf("the idea is approved")
	case contracts.StoryCancelled:
		return conflictf("the idea is cancelled")
	}
	if implementationStatus(story.Status) {
		return conflictf("the plan is approved and in implementation (%s)", story.Status)
	}
	return nil
}

// checkNoActiveRun refuses to go on while a run of the idea is active. A turn
// of the elaboration conversation counts: it reads the same checkout as the
// planner and the reviewer.
func checkNoActiveRun(ctx context.Context, q *db.Queries, storyID string) error {
	turn, err := q.HasActiveChatTurn(ctx, storyID)
	if err != nil {
		return err
	}
	if turn {
		return conflictf("a turn of the elaboration conversation is still running: wait for it or cancel it")
	}
	n, err := q.CountActiveRunsByStory(ctx, storyID)
	if err != nil {
		return err
	}
	if n > 0 {
		return conflictf("a run of this idea is still active")
	}
	return nil
}

// replay returns the run created earlier with the same idempotency key.
func replay(ctx context.Context, q *db.Queries, storyID, key string) (*db.Run, error) {
	if key == "" {
		return nil, nil
	}
	r, err := q.GetRunByRequestKey(ctx, db.GetRunByRequestKeyParams{StoryID: storyID, RequestKey: &key})
	if store.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func keyPtr(key string) *string {
	if key == "" {
		return nil
	}
	return &key
}

// StartRound enqueues the next planner round. Questions of the previous
// round left unanswered are recorded as assumed (recommended option), and
// review findings sent to the planner are attached to this round. The full
// versioned context is stored with the run whatever the mode.
func (s *Service) StartRound(ctx context.Context, storyID, requestKey string, req contracts.StartRoundRequest) (contracts.RunSummary, error) {
	var run db.Run
	err := s.tx(ctx, func(q *db.Queries) error {
		if prev, err := replay(ctx, q, storyID, requestKey); err != nil || prev != nil {
			if prev != nil {
				run = *prev
			}
			return err
		}
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if err := checkOpen(story); err != nil {
			return err
		}
		if err := checkNoActiveRun(ctx, q, storyID); err != nil {
			return err
		}
		completed, err := s.redesignTasks(ctx, story)
		if err != nil {
			return err
		}
		run, err = s.startRound(ctx, q, story, requestKey, req, completed)
		return err
	})
	if err != nil {
		return contracts.RunSummary{}, err
	}
	return s.runSummary(ctx, run), nil
}

// startRound enqueues the next planner round of a locked idea that may
// start one. completed are the units its task already implemented, when the
// task continues after a redesign.
func (s *Service) startRound(ctx context.Context, q *db.Queries, story db.Story, requestKey string, req contracts.StartRoundRequest, completed []completedTask) (db.Run, error) {
	storyID := story.ID
	prev, err := latestPlan(ctx, q, storyID)
	if err != nil {
		return db.Run{}, err
	}
	round := 1
	if prev != nil {
		round = int(prev.Version) + 1
	}
	if round > int(story.MaxRounds) {
		return db.Run{}, conflictf("round limit reached (%d): raise max_rounds or force the plan as ready", story.MaxRounds)
	}
	model, mode := req.Model, req.Mode
	if model == "" {
		model = story.Model
	}
	if mode == "" {
		mode = story.RoundMode
	}
	if err := s.checkModel(model); err != nil {
		return db.Run{}, err
	}
	if err := s.checkRunnable(ctx, q, contracts.CapabilityPlanClaude, model); err != nil {
		return db.Run{}, err
	}
	if err := checkMode(mode); err != nil {
		return db.Run{}, err
	}
	now := s.now()

	// Unanswered questions of the previous round become assumed
	// decisions, so every round has a complete record.
	questions, err := q.ListQuestions(ctx, storyID)
	if err != nil {
		return db.Run{}, err
	}
	answers, err := q.ListAnswers(ctx, storyID)
	if err != nil {
		return db.Run{}, err
	}
	if prev != nil {
		for _, v := range questionViews(questions, answers, int(prev.Version)) {
			if v.Status != contracts.QuestionOpen {
				continue
			}
			selected := []string{}
			if v.Recommended != "" {
				selected = append(selected, v.Recommended)
			}
			if err := q.InsertAnswer(ctx, db.InsertAnswerParams{StoryID: storyID, Round: int32(v.Round), QuestionKey: v.ID, Selected: selected, Assumed: true, CreatedAt: now}); err != nil {
				return db.Run{}, err
			}
		}
		if answers, err = q.ListAnswers(ctx, storyID); err != nil {
			return db.Run{}, err
		}
	}
	latestRound := 0
	if prev != nil {
		latestRound = int(prev.Version)
	}
	views := questionViews(questions, answers, latestRound)
	if err := q.MarkAnswersUsed(ctx, db.MarkAnswersUsedParams{StoryID: storyID, UsedInRound: ptr32(round)}); err != nil {
		return db.Run{}, err
	}
	noteRows, err := q.ListNotes(ctx, storyID)
	if err != nil {
		return db.Run{}, err
	}
	notes, newNotes := []noteContext{}, []noteContext{}
	for _, n := range noteRows {
		nc := noteContext{Round: int(n.Round), Text: n.Text}
		notes = append(notes, nc)
		if n.UsedInRound == nil {
			newNotes = append(newNotes, nc)
		}
	}
	if err := q.MarkNotesUsed(ctx, db.MarkNotesUsedParams{StoryID: storyID, UsedInRound: ptr32(round)}); err != nil {
		return db.Run{}, err
	}

	reviews, err := q.ListReviews(ctx, storyID)
	if err != nil {
		return db.Run{}, err
	}
	reviewPlan := map[string]int{}
	for _, r := range reviews {
		reviewPlan[r.ID] = int(r.PlanVersion)
	}
	sent, err := q.MarkFindingsSent(ctx, db.MarkFindingsSentParams{StoryID: storyID, Round: ptr32(round)})
	if err != nil {
		return db.Run{}, err
	}
	findings := []findingContext{}
	for _, f := range sent {
		findings = append(findings, findingContext{PlanVersion: reviewPlan[f.ReviewID], Severity: f.Severity, Section: f.PlanSection, Title: f.Title, Detail: f.Detail, Suggestion: f.Suggestion, Note: f.TriageNote})
	}

	body, err := q.GetStoryVersion(ctx, db.GetStoryVersionParams{StoryID: storyID, Version: story.CurrentVersion})
	if err != nil {
		return db.Run{}, err
	}
	src, err := codeOf(ctx, q, story)
	if err != nil {
		return db.Run{}, err
	}
	rc := roundContext{
		Title: story.Title, Round: round, MaxRounds: int(story.MaxRounds), StoryVersion: int(story.CurrentVersion), Story: body.BodyMd,
		RepoPath: src.RepoPath, RepoURL: src.RepoURL, Branch: src.Branch, ContextRepos: src.Context,
		History: answeredHistory(views, false), NewAnswers: answeredHistory(views, true), Findings: findings,
		Notes: notes, NewNotes: newNotes,
		Completed: completed,
	}
	if pol, version, ok, err := activePolicy(ctx, q); err != nil {
		return db.Run{}, err
	} else if ok {
		rc.Policy, rc.PolicyVersion = &pol, version
	}
	if prev != nil {
		rc.PrevPlan = &prevPlan{Version: int(prev.Version), Status: prev.Status, Markdown: prev.PlanMd}
		rc.StoryChanged = prev.StoryVersion != story.CurrentVersion
	}

	// The first round and stateless rounds start a new session; a
	// resumed round continues the session of the previous plan.
	resume := mode == contracts.RoundModeResume && prev != nil && story.SessionID != ""
	sessionID := newUUID()
	prompt := statelessPrompt(rc)
	if resume {
		sessionID = story.SessionID
		prompt = resumePrompt(rc)
	}
	runID := newID("R")
	spec := &contracts.PlanSpec{
		RunID: runID, Model: model, Mode: mode, SessionID: sessionID, Resume: resume,
		Prompt: prompt, StatelessPrompt: statelessPrompt(rc),
		SystemPrompt: planPromptBlob.content, SystemPromptRef: planPromptBlob.ref(),
		OutputSchema: json.RawMessage(planSchemaBlob.content), OutputSchemaRef: planSchemaBlob.ref(),
		PermissionMode: "plan", DisallowedTools: s.cfg.DisallowedTools,
		MaxBudgetUSD: s.cfg.MaxBudgetUSD, TimeoutSeconds: int(s.cfg.PlanTimeout.Seconds()),
	}
	action := contracts.RunnerAction{StoryID: storyID, Round: round, MaxCorrections: int(story.MaxRounds), Plan: spec, Workspace: workspaceAt("", src)}
	input := map[string]any{"context": rc, "resume": resume, "session_id": sessionID, "prompt": prompt, "stateless_prompt": spec.StatelessPrompt, "prompt_ref": planPromptBlob.refString()}
	run, err := s.enqueueRun(ctx, q, story, action, db.InsertRunParams{
		ID: runID, StoryID: storyID, Kind: contracts.KindPlan, Round: int32(round), RequestKey: keyPtr(requestKey),
		Provider: "claude", Model: model, Mode: mode, StoryVersion: story.CurrentVersion,
	}, planPromptBlob, planSchemaBlob, planItemSchema, contracts.ModelCapability(contracts.CapabilityPlanClaude, model), input)
	if err != nil {
		return db.Run{}, err
	}
	p := storyParams(story)
	p.Status, p.StatusReason, p.UpdatedAt = contracts.StoryPlanning, "", now
	if err := q.UpdateStory(ctx, p); err != nil {
		return db.Run{}, err
	}
	return run, nil
}

// workspace is the read-only checkout of the base commit of the idea (the
// branch until a first run records it), or none for an idea without
// repository. Only where the checkout is located matters to its callers.
func workspace(story db.Story, src codeSource) *contracts.Workspace {
	return workspaceAt(story.BaseCommit, src)
}

// workspaceAt is a read-only checkout of base; with none, of the current tip
// of the branch: every round of the planner reads the code as it is now, and
// the commit it read is recorded in its run. A review reads the commit of the
// plan it reviews.
func workspaceAt(base string, src codeSource) *contracts.Workspace {
	if !src.hasCode() {
		return nil
	}
	ref := base
	if ref == "" {
		ref = src.Branch
	}
	if ref == "" {
		ref = "HEAD"
	}
	return &contracts.Workspace{RepoPath: src.RepoPath, RepoURL: src.RepoURL, Branch: src.Branch, BaseRef: ref, ReadOnly: true, ContextRepos: src.Context}
}

func (s *Service) enqueueRun(ctx context.Context, q *db.Queries, story db.Story, action contracts.RunnerAction, run db.InsertRunParams, prompt, schema blob, itemSchema work.Schema, capability string, input any) (db.Run, error) {
	for _, b := range []blob{prompt, schema} {
		if err := q.UpsertSkillBlob(ctx, db.UpsertSkillBlobParams{Sha256: b.ref().SHA256, Name: b.name, Content: b.content}); err != nil {
			return db.Run{}, err
		}
	}
	payload, err := json.Marshal(action)
	if err != nil {
		return db.Run{}, err
	}
	now := s.now()
	inputCommit := ""
	if action.Workspace != nil {
		inputCommit = action.Workspace.BaseRef
	}
	if err := store.InsertWorkItem(ctx, q, work.WorkItem{
		ID: run.ID, PhaseStepID: run.Kind, Kind: run.Kind, Status: work.ItemReady, AvailableAt: now,
		InputGitCommit: inputCommit, MaxAttempts: s.cfg.ItemMaxAttempts, OutputSchema: itemSchema,
		Capability: capability, Payload: payload,
	}); err != nil {
		return db.Run{}, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return db.Run{}, err
	}
	run.WorkItemID = run.ID
	run.Status = contracts.RunQueued
	run.PromptSha256 = prompt.ref().SHA256
	run.SchemaSha256 = schema.ref().SHA256
	run.Input = raw
	run.CreatedAt = now
	if err := q.InsertRun(ctx, run); err != nil {
		return db.Run{}, err
	}
	return q.GetRun(ctx, run.ID)
}

// Limits of the notes of one submission.
const (
	maxNotes   = 20
	maxNoteLen = 10000
)

// SubmitAnswers stores answers to questions of the latest round and notes
// the user adds on their own. Answers and notes are immutable: answering
// again adds a newer answer. A retry with the same request key does not
// duplicate the notes.
func (s *Service) SubmitAnswers(ctx context.Context, storyID, requestKey string, req contracts.AnswersRequest) error {
	notes := []string{}
	for _, n := range req.Notes {
		if n = strings.TrimSpace(n); n != "" {
			notes = append(notes, n)
		}
	}
	if len(req.Answers) == 0 && len(notes) == 0 {
		return invalidf("no answers or notes")
	}
	if len(notes) > maxNotes {
		return invalidf("at most %d notes per submission", maxNotes)
	}
	for _, n := range notes {
		if utf8.RuneCountInString(n) > maxNoteLen {
			return invalidf("a note is longer than %d characters", maxNoteLen)
		}
	}
	return s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if err := checkOpen(story); err != nil {
			return err
		}
		if story.Status == contracts.StoryPlanning {
			return conflictf("a planner round is running")
		}
		prev, err := latestPlan(ctx, q, storyID)
		if err != nil {
			return err
		}
		if prev == nil || int(prev.Version) != req.Round {
			return conflictf("answers must refer to the latest round")
		}
		questions, err := q.ListQuestions(ctx, storyID)
		if err != nil {
			return err
		}
		asked := map[string]db.Question{}
		for _, qq := range questions {
			if int(qq.Round) == req.Round {
				asked[qq.Key] = qq
			}
		}
		now := s.now()
		seen := map[string]bool{}
		for _, a := range req.Answers {
			qq, ok := asked[a.QuestionID]
			if !ok {
				return invalidf("round %d has no question %q", req.Round, a.QuestionID)
			}
			if seen[a.QuestionID] {
				return invalidf("question %q answered twice", a.QuestionID)
			}
			seen[a.QuestionID] = true
			if err := validateAnswer(qq, a); err != nil {
				return invalidf("%s", err.Error())
			}
			selected := a.Selected
			if selected == nil {
				selected = []string{}
			}
			if err := q.InsertAnswer(ctx, db.InsertAnswerParams{StoryID: storyID, Round: int32(req.Round), QuestionKey: a.QuestionID, Selected: selected, FreeText: strings.TrimSpace(a.FreeText), CreatedAt: now}); err != nil {
				return err
			}
		}
		for i, n := range notes {
			if err := q.InsertNote(ctx, db.InsertNoteParams{StoryID: storyID, Round: int32(req.Round), Position: int32(i), Text: n, RequestKey: keyPtr(requestKey), CreatedAt: now}); err != nil {
				return err
			}
		}
		p := storyParams(story)
		p.UpdatedAt = now
		return q.UpdateStory(ctx, p)
	})
}

// ForceReady lets the user accept the latest plan although the planner
// still has questions.
func (s *Service) ForceReady(ctx context.Context, storyID string, version int) error {
	return s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if story.Status == contracts.StoryApproved || story.Status == contracts.StoryCancelled || story.Status == contracts.StoryPlanning {
			return conflictf("the idea is %s", story.Status)
		}
		prev, err := latestPlan(ctx, q, storyID)
		if err != nil {
			return err
		}
		if prev == nil || int(prev.Version) != version {
			return conflictf("only the latest plan version can be forced as ready")
		}
		if prev.Status == contracts.PlanReady || prev.ForcedReady {
			return nil
		}
		if err := q.ForcePlanReady(ctx, db.ForcePlanReadyParams{StoryID: storyID, Version: int32(version)}); err != nil {
			return err
		}
		p := storyParams(story)
		p.Status, p.StatusReason, p.UpdatedAt = contracts.StoryPlanReady, "forced as ready by the user", s.now()
		return q.UpdateStory(ctx, p)
	})
}

// Approve approves a concrete plan version: the latest one, ready (or
// forced), with no run active and every finding of its reviews triaged
// and none sent back to the planner. Reviews of another version do not
// count for this one. When the task of the idea waits for a new plan after
// a redesign, approving it continues or restarts the task (see
// applyRedesign).
func (s *Service) Approve(ctx context.Context, storyID string, version int) error {
	return s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if story.Status == contracts.StoryCancelled {
			return conflictf("the idea is cancelled")
		}
		if story.Status == contracts.StoryApproved {
			return conflictf("the idea is already approved (plan v%d)", deref(story.ApprovedPlanVersion))
		}
		if err := checkNoActiveRun(ctx, q, storyID); err != nil {
			return err
		}
		prev, err := latestPlan(ctx, q, storyID)
		if err != nil {
			return err
		}
		if prev == nil || int(prev.Version) != version {
			return conflictf("only the latest plan version can be approved")
		}
		if prev.Status != contracts.PlanReady && !prev.ForcedReady {
			return conflictf("plan v%d still needs answers: answer, or force it as ready", version)
		}
		n, err := q.CountBlockingFindings(ctx, db.CountBlockingFindingsParams{StoryID: storyID, PlanVersion: int32(version)})
		if err != nil {
			return err
		}
		if n > 0 {
			return conflictf("%d findings of plan v%d are pending or sent to the planner", n, version)
		}
		if _, err := checkSelectionsReady(ctx, q, storyID, int32(version)); err != nil {
			return err
		}
		now := s.now()
		p := storyParams(story)
		p.Status, p.StatusReason = contracts.StoryApproved, ""
		p.ApprovedPlanVersion, p.ApprovedAt, p.UpdatedAt = ptr32(version), &now, now
		if err := q.UpdateStory(ctx, p); err != nil {
			return err
		}
		// The new plan of a task that requested a redesign applies at once.
		if story, err = lockStory(ctx, q, storyID); err != nil {
			return err
		}
		return s.applyRedesign(ctx, q, story, *prev)
	})
}

// StartReview enqueues an adversarial review of a plan version. The
// reviewer gets the idea version the plan was made from, the user's
// decisions up to that plan and the plan; not the planner's reasoning.
func (s *Service) StartReview(ctx context.Context, storyID, requestKey string, req contracts.StartReviewRequest) (contracts.RunSummary, error) {
	var run db.Run
	err := s.tx(ctx, func(q *db.Queries) error {
		if prev, err := replay(ctx, q, storyID, requestKey); err != nil || prev != nil {
			if prev != nil {
				run = *prev
			}
			return err
		}
		story, err := lockStory(ctx, q, storyID)
		if err != nil {
			return err
		}
		if err := checkOpen(story); err != nil {
			return err
		}
		if err := checkNoActiveRun(ctx, q, storyID); err != nil {
			return err
		}
		plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: storyID, Version: int32(req.PlanVersion)})
		if store.IsNoRows(err) {
			return invalidf("plan version %d does not exist", req.PlanVersion)
		}
		if err != nil {
			return err
		}
		model := req.Model
		if model == "" {
			model = story.ReviewModel
		}
		if err := s.checkReviewModel(model); err != nil {
			return err
		}
		if err := s.checkRunnable(ctx, q, contracts.CapabilityReviewCodex, model); err != nil {
			return err
		}
		body, err := q.GetStoryVersion(ctx, db.GetStoryVersionParams{StoryID: storyID, Version: plan.StoryVersion})
		if err != nil {
			return err
		}
		src, err := codeOf(ctx, q, story)
		if err != nil {
			return err
		}
		questions, err := q.ListQuestions(ctx, storyID)
		if err != nil {
			return err
		}
		answers, err := q.ListAnswers(ctx, storyID)
		if err != nil {
			return err
		}
		var decisions []answeredQ
		for _, a := range answeredHistory(questionViews(questions, answers, int(plan.Version)), false) {
			// Only what the planner had seen when writing this plan.
			if a.Round < int(plan.Version) {
				decisions = append(decisions, a)
			}
		}
		noteRows, err := q.ListNotes(ctx, storyID)
		if err != nil {
			return err
		}
		var notes []noteContext
		for _, n := range noteRows {
			// Likewise, only the notes used up to this plan.
			if n.UsedInRound != nil && int(*n.UsedInRound) <= int(plan.Version) {
				notes = append(notes, noteContext{Round: int(n.Round), Text: n.Text})
			}
		}
		planBase := ""
		if pr, err := q.GetRun(ctx, plan.RunID); err == nil {
			planBase = pr.BaseCommit
		} else if !store.IsNoRows(err) {
			return err
		}
		runID := newID("R")
		input := reviewInput(story.Title, int(plan.StoryVersion), body.BodyMd, decisions, notes, int(plan.Version), plan.PlanMd, planTasks(plan.Tasks), planSplits(plan.SplitSuggestions))
		spec := &contracts.ReviewSpec{
			RunID: runID, Provider: "codex", Model: model,
			Prompt: reviewPromptBlob.content, PromptRef: reviewPromptBlob.ref(), Input: input,
			OutputSchema: json.RawMessage(reviewSchemaBlob.content), OutputSchemaRef: reviewSchemaBlob.ref(),
			TimeoutSeconds: int(s.cfg.ReviewTimeout.Seconds()),
		}
		action := contracts.RunnerAction{StoryID: storyID, Round: int(plan.Version), Review: spec, Workspace: workspaceAt(planBase, src)}
		run, err = s.enqueueRun(ctx, q, story, action, db.InsertRunParams{
			ID: runID, StoryID: storyID, Kind: contracts.KindReview, Round: plan.Version, RequestKey: keyPtr(requestKey),
			Provider: "codex", Model: model, StoryVersion: plan.StoryVersion, PlanVersion: ptr32(int(plan.Version)),
		}, reviewPromptBlob, reviewSchemaBlob, reviewItemSchema, contracts.ModelCapability(contracts.CapabilityReviewCodex, model), map[string]any{"input": input, "plan_version": plan.Version, "prompt_ref": reviewPromptBlob.refString()})
		return err
	})
	if err != nil {
		return contracts.RunSummary{}, err
	}
	return s.runSummary(ctx, run), nil
}

// TriageFinding records the user's decision on a finding. A finding sent to
// the planner is attached to the next round; after that it cannot change.
func (s *Service) TriageFinding(ctx context.Context, findingID string, req contracts.TriageRequest) error {
	if !validDecision(req.Decision) {
		return invalidf("decision must be accepted, rejected or sent_to_planner")
	}
	return s.tx(ctx, func(q *db.Queries) error {
		f, err := q.GetFindingForUpdate(ctx, findingID)
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if f.SentInRound != nil {
			return conflictf("the finding was already sent to the planner in round %d", *f.SentInRound)
		}
		story, err := lockStory(ctx, q, f.StoryID)
		if err != nil {
			return err
		}
		if err := checkOpen(story); err != nil {
			return err
		}
		now := s.now()
		return q.TriageFinding(ctx, db.TriageFindingParams{ID: findingID, Triage: req.Decision, TriageNote: strings.TrimSpace(req.Note), TriagedAt: &now})
	})
}

// CancelRun stops a queued run at once, or asks the runner holding it to
// stop (it reports a "cancelled" failure).
func (s *Service) CancelRun(ctx context.Context, runID string) error {
	r, err := s.q().GetRun(ctx, runID)
	if store.IsNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if r.Status != contracts.RunQueued && r.Status != contracts.RunRunning {
		return conflictf("the run already ended (%s)", r.Status)
	}
	if r.Kind == contracts.KindImplementation {
		return s.cancelImplementation(ctx, r)
	}
	immediate, err := s.queue.Cancel(ctx, r.WorkItemID)
	if err != nil {
		return err
	}
	if immediate {
		return s.runFailed(ctx, r.WorkItemID, "cancelled", "cancelled by the user before a runner took it", true, nil, callInfo{})
	}
	return nil
}

func ptr32(n int) *int32 {
	v := int32(n)
	return &v
}

func deref(p *int32) int {
	if p == nil {
		return 0
	}
	return int(*p)
}
