package planning

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// callMetrics is what a finished or failed LLM invocation reports, whatever
// the shape it arrived in (RunMetrics of a plan, review or elaborate result,
// FailureMetrics of a failure).
type callMetrics struct {
	CostUSD    *float64
	DurationMS *int64
	NumTurns   *int
	Usage      json.RawMessage
	ModelUsage json.RawMessage
	ModelsUsed []string
	Estimate   *contracts.TokenEstimate
}

func metricsOfRun(m contracts.RunMetrics) callMetrics {
	cost, dur, turns := m.CostUSD, m.DurationMS, m.NumTurns
	return callMetrics{CostUSD: &cost, DurationMS: &dur, NumTurns: &turns, Usage: m.Usage, ModelUsage: m.ModelUsage, ModelsUsed: m.ModelsUsed, Estimate: m.Estimate}
}

// metricsOfFailure reads the metrics a failed invocation sent (the JSON of
// contracts.FailureMetrics); empty or unreadable metrics give none.
func metricsOfFailure(raw json.RawMessage) callMetrics {
	var f contracts.FailureMetrics
	if len(raw) == 0 || json.Unmarshal(raw, &f) != nil {
		return callMetrics{}
	}
	dur := f.DurationMS
	return callMetrics{CostUSD: f.CostUSD, DurationMS: &dur, NumTurns: f.NumTurns, Usage: f.Usage, ModelUsage: f.ModelUsage, ModelsUsed: f.ModelsUsed, Estimate: f.Estimate}
}

// cliTokens are the tokens the CLI reported for a call. A field the CLI did
// not report stays nil.
type cliTokens struct {
	Input, Output, CacheRead, CacheCreation *int64
}

// tokensFromUsage reads the totals of usage (the result event of the CLI:
// claude names the cache fields cache_read_input_tokens and
// cache_creation_input_tokens, codex cached_input_tokens). With no usage it
// adds up model_usage, whose per-model entries are camelCase.
func tokensFromUsage(usage, modelUsage json.RawMessage) cliTokens {
	var t cliTokens
	var u map[string]json.RawMessage
	if len(usage) > 0 && json.Unmarshal(usage, &u) == nil {
		t.Input = intField(u, "input_tokens")
		t.Output = intField(u, "output_tokens")
		t.CacheRead = intField(u, "cache_read_input_tokens", "cached_input_tokens")
		t.CacheCreation = intField(u, "cache_creation_input_tokens")
	}
	if t.Input != nil || t.Output != nil || t.CacheRead != nil || t.CacheCreation != nil {
		return t
	}
	var mu map[string]map[string]json.RawMessage
	if len(modelUsage) == 0 || json.Unmarshal(modelUsage, &mu) != nil {
		return t
	}
	add := func(dst **int64, v *int64) {
		if v == nil {
			return
		}
		if *dst == nil {
			*dst = new(int64)
		}
		**dst += *v
	}
	for _, m := range mu {
		add(&t.Input, intField(m, "inputTokens"))
		add(&t.Output, intField(m, "outputTokens"))
		add(&t.CacheRead, intField(m, "cacheReadInputTokens"))
		add(&t.CacheCreation, intField(m, "cacheCreationInputTokens"))
	}
	return t
}

func intField(m map[string]json.RawMessage, keys ...string) *int64 {
	for _, k := range keys {
		var f float64
		if raw, ok := m[k]; ok && json.Unmarshal(raw, &f) == nil {
			v := int64(f)
			return &v
		}
	}
	return nil
}

// runInputRefs are the references (ids, versions, hashes) of what a run of
// plan, review or elaborate received; the text itself stays in runs.input.
func runInputRefs(r db.Run) map[string]any {
	refs := map[string]any{
		"idea_version":  r.StoryVersion,
		"round":         r.Round,
		"prompt_sha256": r.PromptSha256,
		"schema_sha256": r.SchemaSha256,
		"mode":          r.Mode,
	}
	if r.PlanVersion != nil {
		refs["plan_version"] = *r.PlanVersion
	}
	var in struct {
		SessionID string `json:"session_id"`
		Resume    bool   `json:"resume"`
		DraftID   string `json:"draft_id"`
		PromptRef string `json:"prompt_ref"`
		Context   struct {
			PrevPlan   *prevPlan        `json:"previous_plan"`
			NewAnswers []answeredQ      `json:"new_answers"`
			NewNotes   []noteContext    `json:"new_notes"`
			Findings   []findingContext `json:"findings"`
		} `json:"context"`
	}
	if json.Unmarshal(r.Input, &in) == nil {
		refs["resume"] = in.Resume
		if in.DraftID != "" {
			refs["draft_id"] = in.DraftID
		}
		if in.PromptRef != "" {
			refs["prompt_ref"] = in.PromptRef
		}
		if p := in.Context.PrevPlan; p != nil {
			refs["previous_plan_version"] = p.Version
		}
		if len(in.Context.NewAnswers) > 0 {
			ids := make([]string, 0, len(in.Context.NewAnswers))
			for _, a := range in.Context.NewAnswers {
				ids = append(ids, fmt.Sprintf("%d:%s", a.Round, a.ID))
			}
			refs["answer_ids"] = ids
		}
		if len(in.Context.NewNotes) > 0 {
			rounds := make([]int, 0, len(in.Context.NewNotes))
			for _, n := range in.Context.NewNotes {
				rounds = append(rounds, n.Round)
			}
			refs["note_rounds"] = rounds
		}
		if len(in.Context.Findings) > 0 {
			refs["findings_count"] = len(in.Context.Findings)
		}
	}
	return refs
}

func callPhaseRole(kind string) (phase, role string) {
	switch kind {
	case contracts.KindPlan:
		return "plan", "planner"
	case contracts.KindReview:
		return "review", "reviewer"
	default:
		return "elaboration", "elaborator"
	}
}

// callInfo is how a call reached the provider, as the call row keeps it.
type callInfo struct {
	SessionID  string
	Resumed    bool
	Fallback   bool
	PromptSent string // full | delta | none; empty: not known
}

// infoOfInvocation reads how a result reached the provider. A runner that
// sends no Invocation is deduced from the older fields: the mode it used, the
// fallback text and the session. A mode of resume sent only what is new.
func infoOfInvocation(inv *contracts.Invocation, sessionID, modeUsed, fallback string) callInfo {
	if inv != nil {
		info := callInfo{SessionID: inv.SessionID, Resumed: inv.Resumed, Fallback: inv.Fallback || inv.FallbackReason != "", PromptSent: inv.PromptSent}
		if info.SessionID == "" {
			info.SessionID = sessionID
		}
		if info.PromptSent == "" {
			info.PromptSent = promptSentOf(info.Resumed)
		}
		return info
	}
	resumed := modeUsed == contracts.RoundModeResume
	return callInfo{SessionID: sessionID, Resumed: resumed, Fallback: fallback != "", PromptSent: promptSentOf(resumed)}
}

// outputInfo reads how an output reached the provider, valid or not: an
// invalid output still cost what it cost and is the call most worth debugging.
func outputInfo(output json.RawMessage) callInfo {
	var o struct {
		Invocation *contracts.Invocation `json:"invocation"`
		SessionID  string                `json:"session_id"`
		ThreadID   string                `json:"thread_id"`
		ModeUsed   string                `json:"mode_used"`
		Fallback   string                `json:"fallback"`
	}
	if json.Unmarshal(output, &o) != nil {
		return callInfo{}
	}
	if o.SessionID == "" {
		o.SessionID = o.ThreadID
	}
	if o.Invocation == nil && o.SessionID == "" && o.ModeUsed == "" && o.Fallback == "" {
		return callInfo{}
	}
	return infoOfInvocation(o.Invocation, o.SessionID, o.ModeUsed, o.Fallback)
}

func promptSentOf(resumed bool) string {
	if resumed {
		return contracts.PromptSentDelta
	}
	return contracts.PromptSentFull
}

// callSource is what the call read: the story or the plan, by version. Sent
// tells whether its text went in the prompt (a resumed session already had it).
type callSource struct {
	Kind    string `json:"kind"` // idea | plan
	Version int32  `json:"version"`
	Sent    bool   `json:"sent"`
}

func sourceOfRun(r db.Run, sent bool) json.RawMessage {
	src := callSource{Kind: "idea", Version: r.StoryVersion, Sent: sent}
	if r.Kind == contracts.KindReview {
		src = callSource{Kind: "plan", Version: deref32(r.PlanVersion), Sent: sent}
	}
	raw, _ := json.Marshal(src)
	return raw
}

// callLinks finds the calls a call of a run is tied to: the one it continues
// (the latest that spoke in the session it asks to resume) and the one it
// answers (the plan round whose questions it carries, or the previous turn of
// the conversation). Either may not exist.
func callLinks(ctx context.Context, q *db.Queries, r db.Run, sessionID string, before time.Time) (previous, responds *int64, err error) {
	storyID := r.StoryID
	if sessionID != "" {
		id, err := q.LatestLLMCallBySession(ctx, db.LatestLLMCallBySessionParams{StoryID: &storyID, SessionID: sessionID, WorkItemID: r.WorkItemID, Before: before})
		if err == nil {
			previous = &id
		} else if !store.IsNoRows(err) {
			return nil, nil, err
		}
	}
	switch r.Kind {
	case contracts.KindPlan:
		var in struct {
			Context struct {
				PrevPlan *prevPlan `json:"previous_plan"`
			} `json:"context"`
		}
		if json.Unmarshal(r.Input, &in) != nil || in.Context.PrevPlan == nil {
			return previous, nil, nil
		}
		pv, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{StoryID: r.StoryID, Version: int32(in.Context.PrevPlan.Version)})
		if store.IsNoRows(err) {
			return previous, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		id, err := q.GetLLMCallIDByRun(ctx, &pv.RunID)
		if err == nil {
			responds = &id
		} else if !store.IsNoRows(err) {
			return nil, nil, err
		}
	case contracts.KindElaborate:
		id, err := q.LatestLLMCallByRole(ctx, db.LatestLLMCallByRoleParams{StoryID: &storyID, Role: "elaborator", WorkItemID: r.WorkItemID, Before: before})
		if err == nil {
			responds = &id
		} else if !store.IsNoRows(err) {
			return nil, nil, err
		}
	}
	return previous, responds, nil
}

const errLeaseLost = "lease_lost"

// startRunCall registers the call of a plan, review or elaborate run as
// running when its work item is leased, and closes the calls that earlier
// attempts of the work item left running (the lease expired or the work went
// back to the queue). It is idempotent by lease. Work items that are not runs
// of ideas register nothing.
func (s *Service) startRunCall(ctx context.Context, lease *work.Lease) error {
	q := s.q()
	r, err := q.GetRunByWorkItem(ctx, lease.WorkItemID)
	if store.IsNoRows(err) || (err == nil && r.Kind == contracts.KindImplementation) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.closeStaleCalls(ctx, q, lease.WorkItemID, int32(lease.Attempt), contracts.RunFailed, errLeaseLost); err != nil {
		return err
	}
	now := s.now()
	phase, role := callPhaseRole(r.Kind)
	var in struct {
		SessionID string `json:"session_id"`
		Resume    bool   `json:"resume"`
		PromptRef string `json:"prompt_ref"`
	}
	_ = json.Unmarshal(r.Input, &in)
	previous, responds, err := callLinks(ctx, q, r, in.SessionID, now)
	if err != nil {
		return err
	}
	round := r.Round
	storyID := r.StoryID
	_, err = q.InsertRunningLLMCall(ctx, db.InsertRunningLLMCallParams{
		StoryID: &storyID, WorkItemID: r.WorkItemID, LeaseAttempt: max(int32(lease.Attempt), 1), Phase: phase, Role: role,
		Round: &round, Provider: r.Provider, Model: r.Model, StartedAt: now, CreatedAt: now,
		AgentSessionID: in.SessionID, PreviousCallID: previous, PromptRef: in.PromptRef,
		SourceRef: sourceOfRun(r, !in.Resume), RespondsToCallID: responds,
	})
	return err
}

// closeStaleCalls closes the running calls of a work item that belong to an
// attempt before belowAttempt.
func (s *Service) closeStaleCalls(ctx context.Context, q *db.Queries, workItemID string, belowAttempt int32, status, errorKind string) error {
	_, err := q.CloseRunningLLMCalls(ctx, db.CloseRunningLLMCallsParams{
		WorkItemID: workItemID, BelowAttempt: belowAttempt, Status: status, ErrorKind: errorKind, EndedAt: s.now(),
	})
	return err
}

// recordRunCall writes the llm_calls row of a plan, review or elaborate run
// when it ends, in the transaction that ends it: it closes the row that
// startRunCall registered as running, or writes it whole when there is none.
// It is an upsert by lease, so a replayed result or failure does not
// duplicate the call. A run no runner ever took made no call and writes
// nothing.
func (s *Service) recordRunCall(ctx context.Context, q *db.Queries, r db.Run, status, errorKind string, m callMetrics, findings *int, info callInfo, now time.Time) error {
	if r.StartedAt == nil && m.CostUSD == nil && m.Usage == nil && m.Estimate == nil {
		return nil
	}
	started := r.CreatedAt
	if r.StartedAt != nil {
		started = *r.StartedAt
	}
	phase, role := callPhaseRole(r.Kind)
	refs := runInputRefs(r)
	if r.Kind == contracts.KindElaborate {
		// The message of the conversation this turn answers.
		if msg, err := q.GetChatMessageByRun(ctx, &r.ID); err == nil {
			refs["chat_id"], refs["message_id"], refs["message_seq"] = msg.ChatID, msg.ID, msg.Seq
		} else if !store.IsNoRows(err) {
			return err
		}
	}
	rawRefs, _ := json.Marshal(refs)
	if info.PromptSent == "" {
		// A failure carries no invocation: what was asked is all that is known.
		resume, _ := refs["resume"].(bool)
		info.PromptSent = promptSentOf(resume)
	}
	storyID := r.StoryID
	round := r.Round
	p := db.InsertLLMCallParams{
		StoryID: &storyID, ExecutionID: r.ExecutionID, RunID: &r.ID, WorkItemID: r.WorkItemID, LeaseAttempt: max(r.Attempt, 1),
		Phase: phase, Role: role, Round: &round, Provider: r.Provider, Model: r.Model, ModelsUsed: m.ModelsUsed,
		Status: status, ErrorKind: errorKind, StartedAt: started, EndedAt: &now, CreatedAt: now,
		Usage: m.Usage, ModelUsage: m.ModelUsage, InputRefs: rawRefs, CostUsd: m.CostUSD, DurationMs: m.DurationMS,
	}
	p.AgentSessionID, p.Resumed, p.Fallback, p.PromptSent = info.SessionID, info.Resumed, info.Fallback, info.PromptSent
	p.PromptRef, _ = refs["prompt_ref"].(string)
	p.SourceRef = sourceOfRun(r, info.PromptSent == contracts.PromptSentFull)
	var err error
	if p.PreviousCallID, p.RespondsToCallID, err = callLinks(ctx, q, r, info.SessionID, started); err != nil {
		return err
	}
	// A call that fell back to a new session continues nothing: the link the
	// running row took from the session it asked for is dropped.
	p.ClearPrevious = info.Fallback && !info.Resumed
	if p.ClearPrevious {
		p.PreviousCallID = nil
	}
	if r.PromptSha256 != "" {
		p.PromptSha256 = &r.PromptSha256
	}
	if m.NumTurns != nil {
		n := int32(*m.NumTurns)
		p.NumTurns = &n
	}
	if findings != nil {
		n := int32(*findings)
		p.FindingsCount = &n
	}
	t := tokensFromUsage(m.Usage, m.ModelUsage)
	p.InputTokens, p.OutputTokens, p.CacheReadTokens, p.CacheCreationTokens = t.Input, t.Output, t.CacheRead, t.CacheCreation
	if m.Estimate != nil {
		in, out := m.Estimate.InputTokens, m.Estimate.OutputTokens
		p.EstInputTokens, p.EstOutputTokens, p.EstMethod = &in, &out, m.Estimate.Method
	}
	// step_attempts exist only for the steps of a task: plan, review and
	// elaborate runs have none, so the link stays NULL.
	if a, err := q.GetStepAttemptByLease(ctx, db.GetStepAttemptByLeaseParams{WorkItemID: r.WorkItemID, LeaseAttempt: p.LeaseAttempt}); err == nil {
		p.StepAttemptID = &a.ID
	} else if !store.IsNoRows(err) {
		return err
	}
	return q.InsertLLMCall(ctx, p)
}

// outputMetrics is the "metrics" member of a stored plan, review or elaborate
// output, in the shape metricsOfFailure reads; an invalid output still cost
// what its metrics say.
func outputMetrics(output json.RawMessage) json.RawMessage {
	var o struct {
		Metrics json.RawMessage `json:"metrics"`
	}
	if json.Unmarshal(output, &o) != nil {
		return nil
	}
	return o.Metrics
}
