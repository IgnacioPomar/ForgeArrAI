package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		sessionID: spec.SessionID, resume: spec.Resume, prompt: spec.Prompt, statelessPrompt: spec.StatelessPrompt,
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
