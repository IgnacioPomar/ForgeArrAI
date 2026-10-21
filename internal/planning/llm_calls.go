package planning

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dor/internal/store"
	"dor/internal/store/db"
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
		"idea_version":  r.IdeaVersion,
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

// recordRunCall writes the llm_calls row of a plan, review or elaborate run
// when it ends, in the transaction that ends it. It is an upsert by lease, so
// a replayed result or failure does not duplicate the call. A run no runner
// ever took made no call and writes nothing.
func (s *Service) recordRunCall(ctx context.Context, q *db.Queries, r db.Run, status, errorKind string, m callMetrics, findings *int, now time.Time) error {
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
	ideaID := r.IdeaID
	round := r.Round
	p := db.InsertLLMCallParams{
		IdeaID: &ideaID, TaskID: r.TaskID, RunID: &r.ID, WorkItemID: r.WorkItemID, LeaseAttempt: max(r.Attempt, 1),
		Phase: phase, Role: role, Round: &round, Provider: r.Provider, Model: r.Model, ModelsUsed: m.ModelsUsed,
		Status: status, ErrorKind: errorKind, StartedAt: started, EndedAt: &now, CreatedAt: now,
		Usage: m.Usage, ModelUsage: m.ModelUsage, InputRefs: rawRefs, CostUsd: m.CostUSD, DurationMs: m.DurationMS,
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
