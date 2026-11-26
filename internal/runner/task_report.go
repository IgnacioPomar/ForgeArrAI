package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dor/pkg/contracts"
)

// builtinReporterPrompt is the instruction of the Task reporter when the
// server pins no skill.
const builtinReporterPrompt = `You write the report of a Task of a software story from what its Subtasks reported.
Write in the language of the summaries. Do not invent anything that is not in them and do not read or change the repository.
The report is Markdown with the sections "## Resumen", "## Cambios", "## Decisiones y desviaciones" and "## Pendientes y riesgos".
Answer only through the structured output: {"report_md": "<the report>"}.`

// taskReportArgs builds the Claude Code arguments of the reporter: plan mode
// (read only) and the structured output.
func taskReportArgs(spec *contracts.TaskReportSpec, sessionID string, resume bool) []string {
	return readOnlyArgs(spec.Model, "plan", reporterSystemPrompt(spec), json.RawMessage(contracts.TaskReportSchema), spec.MaxBudgetUSD, nil, sessionID, resume)
}

func reporterSystemPrompt(spec *contracts.TaskReportSpec) string {
	if strings.TrimSpace(spec.Prompt) != "" {
		return spec.Prompt
	}
	return builtinReporterPrompt
}

// taskReportInput is what the reporter reports on: the Task and, per
// Subtask, its summary and its report.
func taskReportInput(spec *contracts.TaskReportSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Task %s: %s\n", spec.TaskID, spec.Title)
	if spec.StoryTitle != "" {
		fmt.Fprintf(&b, "\nStory: %s\n", spec.StoryTitle)
	}
	if spec.MergeCommit != "" {
		fmt.Fprintf(&b, "\nMerged into the story at %s.\n", spec.MergeCommit)
	}
	for _, s := range spec.Subtasks {
		fmt.Fprintf(&b, "\n## Subtask %s: %s\n", s.ID, s.Title)
		if s.Commit != "" {
			fmt.Fprintf(&b, "\nCommit: %s\n", s.Commit)
		}
		fmt.Fprintf(&b, "\n### Summary\n\n%s\n", s.Summary)
		if s.ReportMD != "" {
			fmt.Fprintf(&b, "\n### Report\n\n%s\n", s.ReportMD)
		}
	}
	return b.String()
}

func taskReportResult(r *claudeResult) (res contracts.TaskReportResult, repairable bool, err error) {
	if r == nil {
		return res, false, errors.New("the CLI ended without a result event")
	}
	if r.IsError || r.Subtype != "success" {
		return res, false, fmt.Errorf("the CLI reported %s: %s", r.Subtype, tail(r.Result, 1000))
	}
	if len(r.StructuredOutput) == 0 || string(r.StructuredOutput) == "null" {
		return res, true, errors.New("no structured output")
	}
	if err := json.Unmarshal(r.StructuredOutput, &res); err != nil {
		return res, true, err
	}
	if strings.TrimSpace(res.ReportMD) == "" {
		return res, true, errors.New("report_md is empty")
	}
	return res, true, nil
}

// runTaskReport runs the reporter of a Task, read only: it works from the
// text of the spec in an empty scratch directory (no repository), so it
// cannot change anything. The report comes from the structured output of the
// transcript.
func (w *Worker) runTaskReport(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (contracts.TaskReportOutput, error) {
	spec := action.TaskReport
	acc := &metricsAcc{start: time.Now()}
	ctx, cancel := withTimeout(ctx, spec.TimeoutSeconds)
	defer cancel()
	dir, base, _, err := prepareReadOnly(ctx, w.cfg.Workdir, w.cfg.RepoRoot, orDefault(action.StoryID, spec.StoryID), nil)
	if err != nil {
		return contracts.TaskReportOutput{}, workspaceError(err)
	}
	logFile, logPath, err := w.openLog(action, "task-report")
	if err != nil {
		return contracts.TaskReportOutput{}, err
	}
	defer logFile.Close()

	out := contracts.TaskReportOutput{Outcome: contracts.OutcomeReported, Model: spec.Model, LogsRef: logPath}
	input := taskReportInput(spec)
	var result contracts.TaskReportResult
	run, err := w.runClaudeReadOnly(ctx, sink, claudeReadOnly{
		who: "reporter", model: spec.Model, dir: dir, base: base, log: logFile,
		sessionID: spec.SessionID, resume: action.Attempt > 1, prompt: input, systemPrompt: reporterSystemPrompt(spec), statelessPrompt: input,
		timeoutSeconds: spec.TimeoutSeconds,
		acc:            acc,
		header: func(label, sessionID string) string {
			return fmt.Sprintf("━━ informe de Task %s · %s · %s · sesión %s", spec.TaskID, spec.Model, label, short(sessionID))
		},
		args: func(sessionID string, resume bool) []string {
			return append(taskReportArgs(spec, sessionID, resume), w.cfg.PlanClaudeArgs...)
		},
		parse: func(r *claudeResult) (bool, error) {
			var repairable bool
			var verr error
			result, repairable, verr = taskReportResult(r)
			return repairable, verr
		},
	})
	out.Invocation = &run.invocation
	if err != nil {
		return out, err
	}
	out.ReportMD = strings.TrimSpace(result.ReportMD)
	out.SessionID = run.sessionID
	out.Metrics = run.acc.metrics(run.all.modelListMainFirst())
	w.hub.Line(PanelAgent, fmt.Sprintf("✔ informe de Task %s · $%.4f", spec.TaskID, out.Metrics.CostUSD))
	return out, nil
}
