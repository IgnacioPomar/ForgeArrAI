package planning

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// callExtra is what the list of calls adds to a call from the rest of the
// idea: what it produced, the answers and notes of its round, what a person
// still has to do on it and whether it is already closed to answers.
type callExtra struct {
	result   *contracts.TraceResult
	input    *contracts.TraceRoundInput
	pending  *contracts.TracePending
	readOnly bool
}

// callAnnotations is the output of annotateCalls: the extras by call id, the
// integration operations with no call (rows of kind operation) and what each
// of them waits for.
type callAnnotations struct {
	byCall    map[int64]*callExtra
	operation []contracts.TraceCall
	// views are the task views read in this request: building one is not
	// cheap, so each task is read once.
	views map[string]*contracts.ExecutionView
}

// executionView reads a task once per request; nil when it cannot be read.
func (s *Service) executionView(ctx context.Context, a *callAnnotations, id string) *contracts.ExecutionView {
	if v, ok := a.views[id]; ok {
		return v
	}
	var out *contracts.ExecutionView
	if tv, err := s.executions.Get(ctx, id); err == nil {
		out = &tv
	}
	a.views[id] = out
	return out
}

func (a *callAnnotations) extra(id int64) *callExtra {
	if a.byCall[id] == nil {
		a.byCall[id] = &callExtra{}
	}
	return a.byCall[id]
}

// setPending marks what a call waits for; the first reason stays.
func (a *callAnnotations) setPending(id int64, kind string, count int) {
	if e := a.extra(id); e.pending == nil {
		e.pending = &contracts.TracePending{Kind: kind, Count: max(count, 1)}
	}
}

// annotateCalls derives, from all the calls of an idea (not only the ones the
// request shows: what is superseded or pending depends on the rest), the
// extras of each one. A task without idea only has its task pauses.
func (s *Service) annotateCalls(ctx context.Context, q *db.Queries, storyID string, calls []db.LlmCall) (*callAnnotations, error) {
	a := &callAnnotations{byCall: map[int64]*callExtra{}, views: map[string]*contracts.ExecutionView{}}
	if storyID != "" {
		if err := s.annotateStory(ctx, q, storyID, calls, a); err != nil {
			return nil, err
		}
	}
	s.annotateExecutionPauses(ctx, calls, a)
	return a, nil
}

func (s *Service) annotateStory(ctx context.Context, q *db.Queries, storyID string, calls []db.LlmCall, a *callAnnotations) error {
	story, err := q.GetStory(ctx, storyID)
	if err != nil {
		return err
	}
	byRun := map[string]db.LlmCall{}
	for _, c := range calls {
		if c.RunID != nil {
			byRun[*c.RunID] = c
		}
	}
	if err := s.annotatePlans(ctx, q, story, byRun, a); err != nil {
		return err
	}
	if err := s.annotateReviews(ctx, q, story, byRun, a); err != nil {
		return err
	}
	if err := s.annotateElaboration(ctx, q, story, byRun, a); err != nil {
		return err
	}
	return s.annotateIntegrations(ctx, q, storyID, calls, a)
}

func (s *Service) annotatePlans(ctx context.Context, q *db.Queries, story db.Story, byRun map[string]db.LlmCall, a *callAnnotations) error {
	plans, err := q.ListPlanVersions(ctx, story.ID)
	if err != nil {
		return err
	}
	questions, err := q.ListQuestions(ctx, story.ID)
	if err != nil {
		return err
	}
	answers, err := q.ListAnswers(ctx, story.ID)
	if err != nil {
		return err
	}
	notes, err := q.ListNotes(ctx, story.ID)
	if err != nil {
		return err
	}
	latest := 0
	if len(plans) > 0 {
		latest = int(plans[len(plans)-1].Version)
	}
	open := 0
	for _, v := range questionViews(questions, answers, latest) {
		if v.Status == contracts.QuestionOpen && v.Round == latest {
			open++
		}
	}
	asks := story.Status == contracts.StoryAwaitingAnswers || story.Status == contracts.StoryRoundLimit
	asked := map[int32]bool{}
	for _, qu := range questions {
		asked[qu.Round] = true
	}
	for _, pv := range plans {
		c, ok := byRun[pv.RunID]
		if !ok {
			continue
		}
		e := a.extra(c.ID)
		e.result = &contracts.TraceResult{Kind: "plan", Version: int(pv.Version)}
		if c.Round != nil {
			in := &contracts.TraceRoundInput{AnswerIDs: []int64{}, NoteIDs: []int64{}}
			for _, an := range answers {
				if an.UsedInRound != nil && *an.UsedInRound == *c.Round {
					in.AnswerIDs = append(in.AnswerIDs, an.ID)
				}
			}
			for _, n := range notes {
				if n.UsedInRound != nil && *n.UsedInRound == *c.Round {
					in.NoteIDs = append(in.NoteIDs, n.ID)
				}
			}
			e.input = in
		}
		switch {
		case int(pv.Version) == latest && asks && open > 0:
			a.setPending(c.ID, contracts.PendingQuestions, open)
		case asked[pv.Version]:
			e.readOnly = true
		}
	}
	return nil
}

func (s *Service) annotateReviews(ctx context.Context, q *db.Queries, story db.Story, byRun map[string]db.LlmCall, a *callAnnotations) error {
	reviews, err := q.ListReviews(ctx, story.ID)
	if err != nil {
		return err
	}
	findings, err := q.ListFindings(ctx, story.ID)
	if err != nil {
		return err
	}
	plans, err := q.ListPlanVersions(ctx, story.ID)
	if err != nil {
		return err
	}
	latest := int32(0)
	if len(plans) > 0 {
		latest = plans[len(plans)-1].Version
	}
	total, untriaged := map[string]int{}, map[string]int{}
	for _, f := range findings {
		total[f.ReviewID]++
		if f.Triage == contracts.TriagePending {
			untriaged[f.ReviewID]++
		}
	}
	for _, r := range reviews {
		// The selection policy records its findings as a review of the plan run:
		// those belong to the planner call, not to a review call.
		c, ok := byRun[r.RunID]
		if !ok || c.Role != "reviewer" {
			continue
		}
		e := a.extra(c.ID)
		e.result = &contracts.TraceResult{Kind: "review", ID: r.ID, Version: int(r.PlanVersion)}
		switch {
		case untriaged[r.ID] > 0 && r.PlanVersion == latest:
			a.setPending(c.ID, contracts.PendingFindings, untriaged[r.ID])
		case total[r.ID] > 0:
			e.readOnly = true
		}
	}
	return nil
}

func (s *Service) annotateElaboration(ctx context.Context, q *db.Queries, story db.Story, byRun map[string]db.LlmCall, a *callAnnotations) error {
	chat, err := q.GetStoryChatByStory(ctx, story.ID)
	if store.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	msgs, err := q.ListChatMessages(ctx, chat.ID)
	if err != nil {
		return err
	}
	drafts, err := q.ListChatDrafts(ctx, chat.ID)
	if err != nil {
		return err
	}
	draftOf := map[string]string{}
	for _, d := range drafts {
		if d.MessageID != nil {
			draftOf[*d.MessageID] = d.ID
		}
	}
	waiting := -1 // the last message, when it is a finished answer that waits for the user
	if n := len(msgs); n > 0 && story.Status == contracts.StoryDraft {
		if m := msgs[n-1]; m.Role == contracts.ChatRoleAssistant && m.Status == contracts.ChatDone {
			waiting = n - 1
		}
	}
	for i, m := range msgs {
		if m.RunID == nil || m.Role != contracts.ChatRoleAssistant {
			continue
		}
		c, ok := byRun[*m.RunID]
		if !ok {
			continue
		}
		e := a.extra(c.ID)
		e.result = &contracts.TraceResult{Kind: "message", ID: m.ID}
		if d, ok := draftOf[m.ID]; ok {
			e.result = &contracts.TraceResult{Kind: "draft", ID: d}
		}
		switch {
		case i == waiting:
			a.setPending(c.ID, contracts.PendingChat, 1)
		case m.Status == contracts.ChatDone:
			e.readOnly = true
		}
	}
	return nil
}

// integrationWaits says whether an integration operation waits for a person
// and how many questions it carries: a candidate checked (publish, override)
// or a resolution of conflicts paused for a decision.
func (s *Service) integrationWaits(ctx context.Context, q *db.Queries, a *callAnnotations, op db.IntegrationOperation) (bool, int) {
	switch op.Status {
	case contracts.IntegrationOpReady:
		return true, 1
	case contracts.IntegrationOpResolving:
		if s.executions == nil {
			return false, 0
		}
		branch, err := q.GetStoryBranch(ctx, op.StoryBranchID)
		if err != nil {
			return false, 0
		}
		tv := s.executionView(ctx, a, branch.ExecutionID)
		if tv == nil || tv.StoryIntegration == nil || tv.StoryIntegration.OperationID != op.ID {
			return false, 0
		}
		if r := tv.StoryIntegration.Resolution; r != nil && r.Pause != nil {
			return true, len(r.Pause.Questions)
		}
	}
	return false, 0
}

// operationCallStatus maps the status of an integration operation to the one
// of a call, for the row of an operation that made no call.
func operationCallStatus(status string) string {
	switch status {
	case contracts.IntegrationOpPreparing, contracts.IntegrationOpResolving, contracts.IntegrationOpPublishing:
		return contracts.RunRunning
	case contracts.IntegrationOpCancelled:
		return contracts.RunCancelled
	case contracts.IntegrationOpFailed, contracts.IntegrationOpStale:
		return contracts.RunFailed
	}
	return contracts.RunSucceeded
}

func (s *Service) annotateIntegrations(ctx context.Context, q *db.Queries, storyID string, calls []db.LlmCall, a *callAnnotations) error {
	ops, err := q.ListIntegrationOperations(ctx, storyID)
	if err != nil {
		return err
	}
	latestOf := map[string]db.LlmCall{} // the most recent call of each operation
	for _, c := range calls {
		if c.OperationID != "" && c.ID > latestOf[c.OperationID].ID {
			latestOf[c.OperationID] = c
		}
	}
	for _, op := range ops {
		waits, count := s.integrationWaits(ctx, q, a, op)
		// An operation still in progress is neither pending nor closed; only a
		// finished one has its answers fixed.
		closed := integrationClosed(op.Status)
		c, hasCall := latestOf[op.ID]
		if !hasCall {
			row := contracts.TraceCall{
				Kind: contracts.TraceKindOperation, Phase: "integration", Role: "integration", OperationID: op.ID, StoryID: storyID,
				Status: operationCallStatus(op.Status), StartedAt: op.CreatedAt, EndedAt: op.CompletedAt,
			}
			if waits {
				row.Pending = &contracts.TracePending{Kind: contracts.PendingIntegration, Count: max(count, 1)}
			}
			row.ReadOnly = closed
			a.operation = append(a.operation, row)
			continue
		}
		e := a.extra(c.ID)
		if op.MergeReportID != "" {
			e.result = &contracts.TraceResult{Kind: "integration_report", ID: op.MergeReportID}
		}
		if waits {
			a.setPending(c.ID, contracts.PendingIntegration, count)
		} else if closed {
			e.readOnly = true
		}
	}
	return nil
}

// integrationClosed says whether an integration operation is over.
func integrationClosed(status string) bool {
	switch status {
	case contracts.IntegrationOpIntegrated, contracts.IntegrationOpNoChanges, contracts.IntegrationOpCancelled,
		contracts.IntegrationOpFailed, contracts.IntegrationOpStale:
		return true
	}
	return false
}

// pickPauseCall is the call a task paused at: the latest one of the step the
// pause names, or the latest of the task when none matches.
func pickPauseCall(calls []db.LlmCall, p *contracts.ExecutionPause) *db.LlmCall {
	var pick, last *db.LlmCall
	for i, c := range calls {
		if last == nil || c.ID > last.ID {
			last = &calls[i]
		}
		if c.StepID == p.StepID && (p.Task == "" || c.TaskID == p.Task) && (pick == nil || c.ID > pick.ID) {
			pick = &calls[i]
		}
	}
	if pick == nil {
		return last
	}
	return pick
}

// annotateExecutionPauses marks the call a paused task stopped at: the latest one
// of the step the pause names, or the latest of the task.
func (s *Service) annotateExecutionPauses(ctx context.Context, calls []db.LlmCall, a *callAnnotations) {
	// The idea does not always move to PAUSED (a correction task pauses with
	// the idea in another status), so no status of the idea gates the search.
	// Each task view is built once per request, whatever reads it.
	if s.executions == nil {
		return
	}
	byExecution := map[string][]db.LlmCall{}
	var ids []string
	for _, c := range calls {
		if c.ExecutionID == "" || c.OperationID != "" {
			continue
		}
		if byExecution[c.ExecutionID] == nil {
			ids = append(ids, c.ExecutionID)
		}
		byExecution[c.ExecutionID] = append(byExecution[c.ExecutionID], c)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !s.executions.WaitingHuman(id) {
			continue // only a task that waits has a pause: its view is not built
		}
		tv := s.executionView(ctx, a, id)
		if tv == nil || tv.Status != contracts.ExecutionWaitingHuman || tv.Pause == nil || tv.Pause.Response != nil {
			continue
		}
		if pick := pickPauseCall(byExecution[id], tv.Pause); pick != nil {
			a.setPending(pick.ID, contracts.PendingExecutionPause, len(tv.Pause.Questions))
		}
	}
}

// traceSource reads the source of a call row; nil when it has none.
func traceSource(storyID string, raw json.RawMessage) *contracts.TraceSource {
	var cs callSource
	if len(raw) == 0 || json.Unmarshal(raw, &cs) != nil || cs.Kind == "" {
		return nil
	}
	return &contracts.TraceSource{Kind: cs.Kind, Version: int(cs.Version), Sent: cs.Sent, Link: fmt.Sprintf("/api/v1/stories/%s", storyID)}
}

// summarizePending counts the calls that wait for a person and names the
// oldest one.
func summarizePending(calls []contracts.TraceCall) contracts.TracePendingSummary {
	var sum contracts.TracePendingSummary
	var oldest *contracts.TraceCall
	for i := range calls {
		c := &calls[i]
		if c.Pending == nil {
			continue
		}
		sum.Count++
		if oldest == nil || c.StartedAt.Before(oldest.StartedAt) || (c.StartedAt.Equal(oldest.StartedAt) && c.ID < oldest.ID) {
			oldest = c
		}
	}
	if oldest != nil {
		sum.OldestCallID, sum.OldestOperationID = oldest.ID, ""
		if oldest.Kind == contracts.TraceKindOperation {
			sum.OldestOperationID = oldest.OperationID
		}
	}
	return sum
}
