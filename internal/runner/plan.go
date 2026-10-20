package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"dor/pkg/contracts"
)

// runCLI runs an agent CLI in dir, rendering its output in the agent panel
// and handing every raw line to observe.
func (w *Worker) runCLI(ctx context.Context, bin string, args []string, dir string, stdin io.Reader, render func(string) (string, bool), observe func(string), log *os.File) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdin = stdin // nil reads from /dev/null: the CLI never waits for input
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 15 * time.Second
	stdout := &lineWriter{hub: w.hub, panel: PanelAgent, file: log, transform: render, observe: observe}
	var stderr strings.Builder
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	stdout.Flush()
	msg := strings.TrimSpace(stderr.String())
	if msg != "" {
		for _, line := range strings.Split(tail(msg, 4096), "\n") {
			w.hub.Line(PanelAgent, "stderr: "+line)
		}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return fmt.Errorf("%s exited with code %d: %s", filepath.Base(bin), exitErr.ExitCode(), tail(msg, 2048))
	}
	return err
}

// metricsAcc adds up the CLI invocations of one run (main, fallback,
// repair). Usage keeps one entry per invocation.
type metricsAcc struct {
	start   time.Time
	cost    float64
	turns   int
	results int
	usage   []map[string]any
}

func (m *metricsAcc) addClaude(label string, t *claudeTranscript) {
	m.results += t.results
	entry := map[string]any{"invocation": label, "result_events": t.results}
	if t.last != nil {
		m.cost += t.last.TotalCostUSD
		m.turns += t.last.NumTurns
		entry["cost_usd"] = t.last.TotalCostUSD
		entry["num_turns"] = t.last.NumTurns
		entry["duration_ms"] = t.last.DurationMS
		entry["subtype"] = t.last.Subtype
		entry["usage"] = t.last.Usage
		entry["model_usage"] = t.last.ModelUsage
		entry["permission_denials"] = t.last.PermissionDenied
	}
	m.usage = append(m.usage, entry)
}

func (m *metricsAcc) metrics(models []string) contracts.RunMetrics {
	usage, _ := json.Marshal(m.usage)
	var perModel []json.RawMessage
	for _, u := range m.usage {
		if raw, ok := u["model_usage"].(json.RawMessage); ok && len(raw) > 0 {
			perModel = append(perModel, raw)
		}
	}
	modelUsage, _ := json.Marshal(perModel)
	if models == nil {
		models = []string{}
	}
	return contracts.RunMetrics{
		CostUSD: m.cost, DurationMS: time.Since(m.start).Milliseconds(), NumTurns: m.turns,
		Usage: usage, ModelUsage: modelUsage, ModelsUsed: models, ResultEvents: m.results,
	}
}

// planArgs builds the Claude Code arguments of a planner invocation. The
// prompt goes on stdin: a full stateless context can exceed the 128 KiB
// limit of a single command-line argument.
func planArgs(spec *contracts.PlanSpec, sessionID string, resume bool) []string {
	return readOnlyArgs(spec.Model, spec.PermissionMode, spec.SystemPrompt, spec.OutputSchema, spec.MaxBudgetUSD, spec.DisallowedTools, sessionID, resume)
}

// readOnlyArgs builds the arguments of a headless Claude Code invocation
// that answers with a structured output.
func readOnlyArgs(model, permissionMode, systemPrompt string, schema json.RawMessage, maxBudgetUSD float64, disallowed []string, sessionID string, resume bool) []string {
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if model != "" {
		args = append(args, "--model", model)
	}
	if permissionMode != "" {
		args = append(args, "--permission-mode", permissionMode)
	}
	if systemPrompt != "" {
		args = append(args, "--append-system-prompt", systemPrompt)
	}
	if len(schema) > 0 {
		args = append(args, "--json-schema", string(schema))
	}
	if maxBudgetUSD > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(maxBudgetUSD, 'f', -1, 64))
	}
	if resume {
		args = append(args, "--resume", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
	}
	// Variadic flag last, so it does not swallow other arguments.
	if len(disallowed) > 0 {
		args = append(args, "--disallowedTools", strings.Join(disallowed, ","))
	}
	return args
}

// planResult reads the structured output of the last result event.
// repairable is false when the CLI itself reported an error (budget,
// turns, API): asking again would not help.
func planResult(r *claudeResult) (res contracts.PlanResult, repairable bool, err error) {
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
	return res, true, res.Validate()
}

const repairPrompt = `Your previous result was rejected by the platform: %s

Return the complete result again through the structured output, fixing that problem. Do not explore the code again unless it is strictly needed.`

// runPlan runs a planner round headless in plan mode on a read-only
// checkout. It resumes the provider session when asked and falls back to a
// new session with the full versioned context if the resume fails. An
// invalid structured output gets one repair turn. The output, metrics and
// subagents come from the transcript, never from what the model says
// about itself.
func (w *Worker) runPlan(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (contracts.PlanOutput, error) {
	spec := action.Plan
	acc := &metricsAcc{start: time.Now()}
	ctx, cancel := withTimeout(ctx, spec.TimeoutSeconds)
	defer cancel()
	dir, base, head, err := prepareReadOnly(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.IdeaID, action.Workspace)
	if err != nil {
		return contracts.PlanOutput{}, workspaceError(err)
	}
	logFile, logPath, err := w.openLog(action, "plan")
	if err != nil {
		return contracts.PlanOutput{}, err
	}
	defer logFile.Close()

	out := contracts.PlanOutput{Outcome: contracts.OutcomePlanned, ModeUsed: spec.Mode, BaseCommit: base, BranchHead: head, LogsRef: logPath}
	var result contracts.PlanResult
	run, err := w.runClaudeReadOnly(ctx, sink, claudeReadOnly{
		who: "planner", model: spec.Model, dir: dir, base: base, log: logFile,
		sessionID: spec.SessionID, resume: spec.Resume, prompt: spec.Prompt, systemPrompt: spec.SystemPrompt, statelessPrompt: spec.StatelessPrompt,
		timeoutSeconds: spec.TimeoutSeconds,
		acc:            acc,
		header: func(label, sessionID string) string {
			return fmt.Sprintf("━━ plan · idea %s · ronda %d/%d · %s · %s · sesión %s", action.IdeaID, action.Round, action.MaxCorrections, spec.Model, label, short(sessionID))
		},
		args: func(sessionID string, resume bool) []string {
			return append(planArgs(spec, sessionID, resume), w.cfg.PlanClaudeArgs...)
		},
		parse: func(r *claudeResult) (bool, error) {
			var repairable bool
			var verr error
			result, repairable, verr = planResult(r)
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
	out.Result = result
	if out.Result.Questions == nil {
		out.Result.Questions = []contracts.PlanQuestion{}
	}
	out.SessionID = run.sessionID
	out.Metrics = run.acc.metrics(run.all.modelList())
	out.Subagents = run.all.subagentList()
	w.hub.Line(PanelAgent, fmt.Sprintf("✔ plan %s · %d preguntas · %d subagentes · $%.4f", result.Status, len(result.Questions), len(out.Subagents), out.Metrics.CostUSD))
	return out, nil
}

// claudeReadOnly describes a headless Claude Code run on a read-only
// checkout whose result is a structured output: what planner rounds and
// elaboration turns have in common.
type claudeReadOnly struct {
	who             string // names the run in timeout errors
	model           string
	dir, base       string
	log             *os.File
	sessionID       string
	resume          bool
	prompt          string
	systemPrompt    string
	statelessPrompt string // the whole context, for the fallback
	timeoutSeconds  int    // only to name the limit in the error; ctx already carries it
	acc             *metricsAcc
	// header is the line that opens each invocation in the agent panel.
	header func(label, sessionID string) string
	// args builds the CLI arguments of an invocation.
	args func(sessionID string, resume bool) []string
	// parse reads the structured output of a result and keeps it. A
	// repairable error gets one repair turn.
	parse func(*claudeResult) (repairable bool, err error)
}

type claudeReadOnlyRun struct {
	acc       *metricsAcc
	all       *claudeTranscript
	sessionID string
	fallback  string // why a failed resume became a new stateless session
	repaired  bool
}

// runClaudeReadOnly runs the CLI, falls back to a stateless session when a
// resume loads nothing, asks once for a repaired output and checks that the
// checkout was left untouched. The returned run is filled even on error.
func (w *Worker) runClaudeReadOnly(ctx context.Context, sink *eventSink, p claudeReadOnly) (claudeReadOnlyRun, error) {
	run := claudeReadOnlyRun{acc: p.acc, all: newClaudeTranscript()}
	invoke := func(label, sessionID string, resume bool, prompt string) (*claudeTranscript, error) {
		t := newClaudeTranscript()
		stream := &claudeStream{hub: w.hub}
		w.hub.Line(PanelAgent, p.header(label, sessionID))
		runnerEvent(sink, map[string]any{"invocation": label, "session_id": sessionID, "resume": resume, "model": p.model, "dir": p.dir, "base_commit": p.base})
		sink.AddPrompt(p.systemPrompt, prompt)
		err := w.runCLI(ctx, w.cfg.ClaudeBin, p.args(sessionID, resume), p.dir, strings.NewReader(prompt), stream.render, func(line string) {
			t.add(line)
			run.all.add(line)
			sink.Add("claude", line)
		}, p.log)
		run.acc.addClaude(label, t)
		return t, err
	}

	sessionID := p.sessionID
	t, err := invoke("main", sessionID, p.resume, p.prompt)
	if p.resume && ctx.Err() == nil && !t.sawAssistant && (err != nil || t.last == nil || t.last.IsError) {
		reason := "no conversation was loaded"
		if err != nil {
			reason = err.Error()
		}
		run.fallback = "resume of session " + sessionID + " failed: " + tail(reason, 500)
		sessionID = newSessionID()
		w.hub.Line(PanelAgent, "⚠ "+run.fallback+"; nueva sesión con el contexto completo")
		t, err = invoke("fallback-stateless", sessionID, false, p.statelessPrompt)
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return run, &deliveryError{"timeout", fmt.Sprintf("the %s did not finish in %ds", p.who, p.timeoutSeconds)}
		}
		return run, ctx.Err()
	}
	if err != nil {
		return run, &deliveryError{"agent_failed", err.Error()}
	}
	if t.last != nil && t.last.SessionID != "" {
		sessionID = t.last.SessionID
	}
	run.sessionID = sessionID
	repairable, verr := p.parse(t.last)
	if verr != nil && repairable {
		w.hub.Line(PanelAgent, "⚠ salida inválida, turno de reparación: "+verr.Error())
		t2, err := invoke("repair", sessionID, true, fmt.Sprintf(repairPrompt, verr.Error()))
		if err == nil {
			repairable, verr = p.parse(t2.last)
			run.repaired = true
		} else if ctx.Err() != nil {
			return run, ctx.Err()
		}
	}
	// Plan mode is not a guarantee: the checkout must be untouched.
	if err := checkReadOnly(ctx, p.dir, p.base); err != nil {
		return run, &deliveryError{"readonly_violation", err.Error()}
	}
	if verr != nil {
		kind := "invalid_output"
		if !repairable {
			kind = "agent_failed"
		}
		return run, &deliveryError{kind, verr.Error()}
	}
	return run, nil
}

// runReview runs the adversarial review with Codex on the read-only
// checkout. The pinned input goes on stdin; the final message must match
// the output schema. An invalid output is retried once.
func (w *Worker) runReview(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (contracts.ReviewOutput, error) {
	spec := action.Review
	start := time.Now()
	if spec.Provider != "codex" {
		return contracts.ReviewOutput{}, &deliveryError{"unsupported_action", "review provider " + spec.Provider}
	}
	dir, base, _, err := prepareReadOnly(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.IdeaID, action.Workspace)
	if err != nil {
		return contracts.ReviewOutput{}, workspaceError(err)
	}
	if spec.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(spec.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	logFile, logPath, err := w.openLog(action, "review")
	if err != nil {
		return contracts.ReviewOutput{}, err
	}
	defer logFile.Close()
	runDir := filepath.Join(w.cfg.Workdir, "runs", fmt.Sprintf("%s-a%d", action.ID, action.Attempt))
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return contracts.ReviewOutput{}, err
	}
	schemaPath := filepath.Join(runDir, "review_output.schema.json")
	if err := os.WriteFile(schemaPath, spec.OutputSchema, 0o644); err != nil {
		return contracts.ReviewOutput{}, err
	}

	out := contracts.ReviewOutput{Outcome: contracts.OutcomeReviewed, Model: spec.Model, BaseCommit: base, LogsRef: logPath}
	usage := []map[string]any{}
	var verr error
	for attempt := 1; attempt <= 2; attempt++ {
		lastPath := filepath.Join(runDir, fmt.Sprintf("last-message-%d.json", attempt))
		args := []string{"exec", "--json"}
		args = append(args, w.cfg.CodexArgs...)
		args = append(args, "--skip-git-repo-check", "--ephemeral", "--output-schema", schemaPath, "-o", lastPath)
		if spec.Model != "" {
			args = append(args, "-m", spec.Model)
		}
		args = append(args, spec.Prompt)
		sink.AddPrompt("", spec.Prompt+"\n"+spec.Input)
		t := newCodexTranscript()
		w.hub.Line(PanelAgent, fmt.Sprintf("━━ revisión adversaria · idea %s · plan v%d · codex %s · intento %d", action.IdeaID, action.Round, spec.Model, attempt))
		runnerEvent(sink, map[string]any{"invocation": fmt.Sprintf("review-%d", attempt), "model": spec.Model, "dir": dir, "base_commit": base})
		err := w.runCLI(ctx, w.cfg.CodexBin, args, dir, strings.NewReader(spec.Input), renderCodex, func(line string) {
			t.add(line)
			sink.Add("codex", line)
		}, logFile)
		usage = append(usage, map[string]any{"invocation": attempt, "usage": t.usage, "turns": t.turns, "errors": t.errors})
		if t.threadID != "" {
			out.ThreadID = t.threadID
		}
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return out, &deliveryError{"timeout", fmt.Sprintf("the reviewer did not finish in %ds", spec.TimeoutSeconds)}
			}
			return out, ctx.Err()
		}
		if err != nil {
			return out, &deliveryError{"agent_failed", err.Error()}
		}
		out.Metrics.NumTurns += t.turns
		raw, rerr := os.ReadFile(lastPath)
		sink.AddFinalText(string(raw))
		var res contracts.ReviewResult
		switch {
		case rerr != nil:
			verr = fmt.Errorf("%w: no final message", contracts.ErrInvalidPlanResult)
		case json.Unmarshal(raw, &res) != nil:
			verr = fmt.Errorf("%w: final message is not the expected JSON", contracts.ErrInvalidPlanResult)
		default:
			verr = res.Validate()
		}
		if verr == nil {
			if res.Findings == nil {
				res.Findings = []contracts.ReviewFinding{}
			}
			out.Result = res
			break
		}
		w.hub.Line(PanelAgent, "⚠ salida inválida del revisor: "+verr.Error())
	}
	if err := checkReadOnly(ctx, dir, base); err != nil {
		return out, &deliveryError{"readonly_violation", err.Error()}
	}
	if verr != nil {
		return out, &deliveryError{"invalid_output", verr.Error()}
	}
	raw, _ := json.Marshal(usage)
	out.Metrics.Usage = raw
	out.Metrics.DurationMS = time.Since(start).Milliseconds()
	out.Metrics.ModelsUsed = []string{}
	w.hub.Line(PanelAgent, fmt.Sprintf("✔ revisión: %d hallazgos", len(out.Result.Findings)))
	return out, nil
}

// renderCodex shows `codex exec --json` events in the agent panel.
func renderCodex(line string) (string, bool) {
	var ev struct {
		Type string `json:"type"`
		Item struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Command  string `json:"command"`
			ExitCode *int   `json:"exit_code"`
		} `json:"item"`
		Usage map[string]int64 `json:"usage"`
	}
	if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil {
		return line, strings.TrimSpace(line) != ""
	}
	switch {
	case ev.Type == "item.completed" && ev.Item.Type == "agent_message":
		return truncate(strings.ReplaceAll(ev.Item.Text, "\n", " "), 400), true
	case ev.Type == "item.started" && ev.Item.Type == "command_execution":
		return "▶ " + truncate(ev.Item.Command, 160), true
	case ev.Type == "item.completed" && ev.Item.Type == "command_execution" && ev.Item.ExitCode != nil && *ev.Item.ExitCode != 0:
		return fmt.Sprintf("  ⚠ exit %d", *ev.Item.ExitCode), true
	case ev.Type == "turn.completed":
		return fmt.Sprintf("■ fin de turno (%d tokens de entrada, %d de salida)", ev.Usage["input_tokens"], ev.Usage["output_tokens"]), true
	}
	return "", false
}

// runnerEvent records in the transcript what the runner did, as a JSON line.
func runnerEvent(sink *eventSink, fields map[string]any) {
	fields["type"] = "runner"
	raw, _ := json.Marshal(fields)
	sink.Add("runner", string(raw))
}

func (w *Worker) openLog(action *contracts.RunnerAction, kind string) (*os.File, string, error) {
	path := filepath.Join(w.cfg.Workdir, "logs", fmt.Sprintf("%s-a%d.%s.jsonl", action.ID, action.Attempt, kind))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, "", err
	}
	f, err := os.Create(path)
	return f, path, err
}

func newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// withTimeout bounds ctx to seconds; zero or less leaves it unbounded.
func withTimeout(ctx context.Context, seconds int) (context.Context, context.CancelFunc) {
	if seconds <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}
