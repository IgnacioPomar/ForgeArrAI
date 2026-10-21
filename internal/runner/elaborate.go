package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dor/pkg/contracts"
)

// elaborateArgs builds the Claude Code arguments of an elaboration turn.
// Like a planner round it runs in plan mode; the server may only narrow that.
func elaborateArgs(spec *contracts.ElaborateSpec, sessionID string, resume bool) []string {
	mode := spec.PermissionMode
	if mode == "" {
		mode = "plan"
	}
	return readOnlyArgs(spec.Model, mode, spec.SystemPrompt, spec.OutputSchema, spec.MaxBudgetUSD, spec.DisallowedTools, sessionID, resume)
}

// elaborationResult reads the structured output of the last result event.
// repairable is false when the CLI itself reported an error (budget, turns,
// API): asking again would not help.
func elaborationResult(r *claudeResult) (res contracts.ElaborationOutput, repairable bool, err error) {
	if r == nil {
		return res, false, errors.New("the CLI ended without a result event")
	}
	if r.IsError || r.Subtype != "success" {
		return res, false, fmt.Errorf("the CLI reported %s: %s", r.Subtype, tail(r.Result, 1000))
	}
	if len(r.StructuredOutput) == 0 || string(r.StructuredOutput) == "null" {
		return res, true, fmt.Errorf("%w: no structured output", contracts.ErrInvalidPlanResult)
	}
	if err := json.Unmarshal(r.StructuredOutput, &res); err != nil {
		return res, true, fmt.Errorf("%w: %v", contracts.ErrInvalidPlanResult, err)
	}
	if err := res.Validate(); err != nil {
		return res, true, err
	}
	return res, true, nil
}

// runElaborate runs one turn of the elaboration conversation of a story, read
// only, on the checkout of the story (or an empty scratch directory without a
// repository). It shares with runPlan the resume, the stateless fallback, the
// repair turn and the read-only check. The answer comes from the structured
// output of the transcript.
func (w *Worker) runElaborate(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (contracts.ElaborateOutput, error) {
	spec := action.Elaborate
	if spec.Tool == contracts.ChatToolCodex {
		return w.runElaborateCodex(ctx, action, sink)
	}
	if spec.Tool != contracts.ChatToolClaude {
		return contracts.ElaborateOutput{}, &deliveryError{"unsupported_action", "elaborate tool " + spec.Tool}
	}
	acc := &metricsAcc{start: time.Now()}
	ctx, cancel := withTimeout(ctx, spec.TimeoutSeconds)
	defer cancel()
	dir, base, _, err := prepareReadOnly(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.IdeaID, action.Workspace)
	if err != nil {
		return contracts.ElaborateOutput{}, workspaceError(err)
	}
	logFile, logPath, err := w.openLog(action, "elaborate")
	if err != nil {
		return contracts.ElaborateOutput{}, err
	}
	defer logFile.Close()

	out := contracts.ElaborateOutput{Outcome: contracts.OutcomeElaborated, ModeUsed: spec.Mode, Model: spec.Model, BaseCommit: base, LogsRef: logPath}
	var result contracts.ElaborationOutput
	run, err := w.runClaudeReadOnly(ctx, sink, claudeReadOnly{
		who: "assistant", model: spec.Model, dir: dir, base: base, log: logFile,
		sessionID: spec.SessionID, resume: spec.Resume, prompt: spec.Prompt, systemPrompt: spec.SystemPrompt, statelessPrompt: spec.StatelessPrompt,
		timeoutSeconds: spec.TimeoutSeconds,
		acc:            acc,
		header: func(label, sessionID string) string {
			return fmt.Sprintf("━━ elaboración · historia %s · mensaje %d · %s · %s · sesión %s", action.IdeaID, action.Round, spec.Model, label, short(sessionID))
		},
		args: func(sessionID string, resume bool) []string {
			return append(elaborateArgs(spec, sessionID, resume), w.cfg.PlanClaudeArgs...)
		},
		parse: func(r *claudeResult) (bool, error) {
			var repairable bool
			var verr error
			result, repairable, verr = elaborationResult(r)
			return repairable, verr
		},
	})
	out.Fallback, out.Repaired = run.fallback, run.repaired
	out.Invocation = &run.invocation
	if run.fallback != "" {
		out.ModeUsed = contracts.RoundModeStateless
	}
	if err != nil {
		return out, err
	}
	out.Result = result.Normalize()
	out.SessionID = run.sessionID
	out.Metrics = run.acc.metrics(run.all.modelListMainFirst())
	w.hub.Line(PanelAgent, fmt.Sprintf("✔ elaboración · verificación %s · %d referencias · borrador %t · $%.4f", result.Verification.Status, len(out.Result.References), out.Result.DraftMD != nil, out.Metrics.CostUSD))
	return out, nil
}

// runElaborateCodex runs a turn with Codex on the read-only checkout, with the
// invocation of runReview: always stateless (the whole context travels on
// stdin, preceded by the system prompt, which Codex has no flag for), the
// strict output schema and -m. An invalid final message is retried once.
func (w *Worker) runElaborateCodex(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (contracts.ElaborateOutput, error) {
	spec := action.Elaborate
	start := time.Now()
	ctx, cancel := withTimeout(ctx, spec.TimeoutSeconds)
	defer cancel()
	dir, base, _, err := prepareReadOnly(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.IdeaID, action.Workspace)
	if err != nil {
		return contracts.ElaborateOutput{}, workspaceError(err)
	}
	logFile, logPath, err := w.openLog(action, "elaborate")
	if err != nil {
		return contracts.ElaborateOutput{}, err
	}
	defer logFile.Close()
	runDir := filepath.Join(w.cfg.Workdir, "runs", fmt.Sprintf("%s-a%d", action.ID, action.Attempt))
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return contracts.ElaborateOutput{}, err
	}
	schemaPath := filepath.Join(runDir, "elaboration_output.schema.json")
	if err := os.WriteFile(schemaPath, spec.OutputSchema, 0o644); err != nil {
		return contracts.ElaborateOutput{}, err
	}

	out := contracts.ElaborateOutput{Outcome: contracts.OutcomeElaborated, ModeUsed: contracts.RoundModeStateless, Model: spec.Model, BaseCommit: base, LogsRef: logPath}
	input := spec.StatelessPrompt
	if input == "" {
		input = spec.Prompt
	}
	if spec.SystemPrompt != "" {
		input = spec.SystemPrompt + "\n\n---\n\n" + input
	}
	usage := []map[string]any{}
	var verr error
	var result contracts.ElaborationOutput
	for attempt := 1; attempt <= 2; attempt++ {
		lastPath := filepath.Join(runDir, fmt.Sprintf("last-message-%d.json", attempt))
		args := []string{"exec", "--json"}
		args = append(args, w.cfg.CodexArgs...)
		args = append(args, "--skip-git-repo-check", "--ephemeral", "--output-schema", schemaPath, "-o", lastPath)
		if spec.Model != "" {
			args = append(args, "-m", spec.Model)
		}
		args = append(args, "Answer the last message of the conversation on stdin. The final message must be only the JSON object of the output schema.")
		stdin := input
		if attempt > 1 {
			stdin += "\n\n---\n\nYour previous final message was rejected by the platform: " + verr.Error() + "\nAnswer again with only a JSON object that matches the output schema."
		}
		sink.AddPrompt("", stdin)
		t := newCodexTranscript()
		w.hub.Line(PanelAgent, fmt.Sprintf("━━ elaboración · historia %s · mensaje %d · codex %s · intento %d", action.IdeaID, action.Round, spec.Model, attempt))
		runnerEvent(sink, map[string]any{"invocation": fmt.Sprintf("elaborate-%d", attempt), "model": spec.Model, "dir": dir, "base_commit": base})
		err := w.runCLI(ctx, w.cfg.CodexBin, args, dir, strings.NewReader(stdin), renderCodex, func(line string) {
			t.add(line)
			sink.Add("codex", line)
		}, logFile)
		usage = append(usage, map[string]any{"invocation": attempt, "usage": t.usage, "turns": t.turns, "errors": t.errors})
		if t.threadID != "" {
			out.SessionID = t.threadID
		}
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return out, &deliveryError{"timeout", fmt.Sprintf("the assistant did not finish in %ds", spec.TimeoutSeconds)}
			}
			return out, ctx.Err()
		}
		if err != nil {
			return out, &deliveryError{"agent_failed", err.Error()}
		}
		out.Metrics.NumTurns += t.turns
		raw, rerr := os.ReadFile(lastPath)
		sink.AddFinalText(string(raw))
		result = contracts.ElaborationOutput{}
		switch {
		case rerr != nil:
			verr = fmt.Errorf("%w: no final message", contracts.ErrInvalidPlanResult)
		case json.Unmarshal(raw, &result) != nil:
			verr = fmt.Errorf("%w: final message is not the expected JSON", contracts.ErrInvalidPlanResult)
		default:
			verr = result.Validate()
		}
		if verr == nil {
			out.Repaired = attempt > 1
			break
		}
		w.hub.Line(PanelAgent, "⚠ salida inválida del asistente: "+verr.Error())
	}
	if err := checkReadOnly(ctx, dir, base); err != nil {
		return out, &deliveryError{"readonly_violation", err.Error()}
	}
	if verr != nil {
		return out, &deliveryError{"invalid_output", verr.Error()}
	}
	out.Result = result.Normalize()
	raw, _ := json.Marshal(usage)
	out.Metrics.Usage = raw
	out.Metrics.DurationMS = time.Since(start).Milliseconds()
	out.Metrics.ModelsUsed = []string{}
	w.hub.Line(PanelAgent, fmt.Sprintf("✔ elaboración · verificación %s · %d referencias · borrador %t", result.Verification.Status, len(out.Result.References), out.Result.DraftMD != nil))
	return out, nil
}
