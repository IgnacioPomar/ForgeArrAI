package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dor/pkg/contracts"
)

// deliveryError is a typed reason why an agent intervention did not produce
// a valid delivery. It is reported as a non-retryable failure.
type deliveryError struct {
	kind string
	msg  string
}

func (e *deliveryError) Error() string { return e.kind + ": " + e.msg }

// handoff is the structured delivery the agent writes. Extra fields are kept.
type handoff struct {
	Summary      string   `json:"summary"`
	Commit       string   `json:"commit"`
	FilesChanged []string `json:"files_changed"`
	Notes        string   `json:"notes"`
	ReportMD     string   `json:"report_md,omitempty"`
}

// runAgent runs one agent intervention (implementation or correction) and
// validates its delivery: a new commit on the task branch, a clean worktree
// and a handoff whose commit is HEAD. Output on stdout is never parsed to
// detect a delivery.
func (w *Worker) runAgent(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (contracts.AgentOutput, error) {
	spec := action.Agent
	dir, err := ensureWorktree(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.TaskID, action.Workspace)
	if err != nil {
		return contracts.AgentOutput{}, workspaceError(err)
	}
	before, err := headCommit(ctx, dir)
	if err != nil {
		return contracts.AgentOutput{}, &deliveryError{"workspace", err.Error()}
	}
	if spec.Resume && spec.TestedCommit != "" && !sameCommit(before, spec.TestedCommit) {
		return contracts.AgentOutput{}, &deliveryError{"workspace", fmt.Sprintf("worktree HEAD %s is not the tested commit %s", before, spec.TestedCommit)}
	}
	// A unit starts where the previous one ended green (or, for the first
	// one, at HEAD before the agent runs); its commits are squashed on it.
	unitBase := spec.UnitBase
	if spec.Unit != nil && unitBase == "" {
		unitBase = before
	}
	// Only the step that starts the unit runs on its base; later steps of the
	// flow (a style agent, an adversary) run on the latest commit.
	startsUnit := action.InputGitCommit == "" || action.InputGitCommit == spec.UnitBase
	if spec.Unit != nil && !spec.Resume && action.Attempt == 1 && spec.UnitBase != "" && startsUnit && !sameCommit(before, spec.UnitBase) {
		return contracts.AgentOutput{}, &deliveryError{"workspace", fmt.Sprintf("worktree HEAD %s is not the base of the unit %s", before, spec.UnitBase)}
	}

	name := fmt.Sprintf("handoff-r%d-a%d.json", action.Round, action.Attempt)
	if spec.Unit != nil {
		name = fmt.Sprintf("handoff-u%d-r%d-a%d.json", spec.Unit.Index, action.Round, action.Attempt)
	}
	handoffPath := filepath.Join(w.cfg.Workdir, "tasks", action.TaskID, name)
	_ = os.Remove(handoffPath)
	prompt := implementPrompt(action, handoffPath)
	switch {
	case spec.Prompt != "":
		prompt = serverPrompt(spec.Prompt, handoffPath)
	case spec.Resume:
		prompt = fixPrompt(action, handoffPath)
	}
	// A retried first attempt continues the session it already created.
	resume := spec.Resume || action.Attempt > 1

	logPath := filepath.Join(w.cfg.Workdir, "logs", fmt.Sprintf("%s-a%d.agent.jsonl", action.ID, action.Attempt))
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return contracts.AgentOutput{}, err
	}
	logFile, err := os.Create(logPath)
	if err != nil {
		return contracts.AgentOutput{}, err
	}
	defer logFile.Close()

	verb := "implementación"
	if spec.Resume {
		verb = "corrección"
	}
	w.hub.Line(PanelAgent, "")
	w.hub.Line(PanelAgent, agentHeader(verb, action))

	runnerEvent(sink, map[string]any{"invocation": action.StepID + "-" + fmt.Sprint(action.Round), "session_id": spec.SessionID, "resume": resume, "model": spec.Model, "effort": spec.Effort, "unit": unitLabel(spec.Unit), "dir": dir, "base_commit": before})
	stream, err := w.runClaude(ctx, dir, spec.SessionID, spec.Model, spec.Effort, resume, prompt, handoffPath, logFile, sink)
	sessionID := stream.sessionID
	if err != nil {
		if ctx.Err() != nil {
			return contracts.AgentOutput{}, ctx.Err()
		}
		return contracts.AgentOutput{}, &deliveryError{"agent_failed", err.Error()}
	}
	if sessionID == "" {
		sessionID = spec.SessionID
	}

	after, err := headCommit(ctx, dir)
	if err != nil {
		return contracts.AgentOutput{}, &deliveryError{"workspace", err.Error()}
	}
	if after == before {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", "the agent did not create a new commit"}
	}
	if dirty, err := dirtyFiles(ctx, dir); err != nil || dirty != "" {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", "worktree has uncommitted changes after delivery:\n" + dirty}
	}
	raw, err := os.ReadFile(handoffPath)
	if err != nil {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", "handoff not written to " + handoffPath}
	}
	var h handoff
	var obj map[string]any
	if json.Unmarshal(raw, &h) != nil || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", "handoff is not a JSON object"}
	}
	if strings.TrimSpace(h.Summary) == "" || !sameCommit(after, h.Commit) {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", fmt.Sprintf("handoff needs a summary and commit %s (got %q)", after, h.Commit)}
	}
	// One commit per unit: the commits of the unit are squashed into one on
	// top of its base, and the handoff names the new commit.
	if spec.Unit != nil {
		squashed, err := squashUnit(ctx, dir, unitBase)
		if err != nil {
			return contracts.AgentOutput{}, err
		}
		after = squashed
	}
	obj["commit"] = after
	normalized, _ := json.Marshal(obj)
	if spec.Unit != nil {
		_ = os.WriteFile(handoffPath, normalized, 0o644)
	}

	w.hub.Line(PanelAgent, fmt.Sprintf("✔ entrega: commit %s — %s", short(after), h.Summary))
	out := contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: after, SessionID: sessionID, Handoff: normalized, LogsRef: logPath}
	if spec.Unit != nil {
		out.UnitBase = unitBase
	}
	if stream.done {
		out.CostUSD, out.DurationMS, out.NumTurns = &stream.costUSD, &stream.durationMS, &stream.numTurns
	}
	return out, nil
}

// runClaude runs Claude Code headless in dir and streams its progress to the
// agent panel and to sink. The stream it returns holds the session id and the
// metrics reported by the CLI.
func (w *Worker) runClaude(ctx context.Context, dir, sessionID, model, effort string, resume bool, prompt, handoffPath string, log *os.File, sink *eventSink) (*claudeStream, error) {
	args := []string{"-p", prompt, "--output-format", "stream-json", "--verbose"}
	if resume {
		args = append(args, "--resume", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, effortArgs(w.claudeHelp(ctx), effort)...)
	}
	args = append(args, w.cfg.ClaudeArgs...)

	cmd := exec.CommandContext(ctx, w.cfg.ClaudeBin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "FORGE_HANDOFF_PATH="+handoffPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 15 * time.Second

	stream := &claudeStream{hub: w.hub}
	stdout := &lineWriter{hub: w.hub, panel: PanelAgent, file: log, transform: stream.render, observe: func(line string) { sink.Add("claude", line) }}
	var stderr strings.Builder
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	stdout.Flush()
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		for _, line := range strings.Split(tail(msg, 4096), "\n") {
			w.hub.Line(PanelAgent, "stderr: "+line)
		}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stream, fmt.Errorf("claude exited with code %d: %s %s", exitErr.ExitCode(), stream.lastError, tail(stderr.String(), 2048))
		}
		return stream, err
	}
	if stream.isError {
		return stream, fmt.Errorf("claude reported an error: %s", stream.lastError)
	}
	return stream, nil
}

// claudeStream renders `--output-format stream-json` events for the panel.
type claudeStream struct {
	hub       *Hub
	sessionID string
	isError   bool
	lastError string
	// Metrics of the last turn, set once done.
	done       bool
	costUSD    float64
	durationMS int64
	numTurns   int
}

type claudeEvent struct {
	Type       string  `json:"type"`
	Subtype    string  `json:"subtype"`
	SessionID  string  `json:"session_id"`
	Model      string  `json:"model"`
	IsError    bool    `json:"is_error"`
	Result     string  `json:"result"`
	NumTurns   int     `json:"num_turns"`
	CostUSD    float64 `json:"total_cost_usd"`
	DurationMS int64   `json:"duration_ms"`
	Message    struct {
		Content []struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Name    string          `json:"name"`
			Input   json.RawMessage `json:"input"`
			IsError bool            `json:"is_error"`
		} `json:"content"`
	} `json:"message"`
}

func (s *claudeStream) render(line string) (string, bool) {
	var ev claudeEvent
	if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil {
		return line, strings.TrimSpace(line) != ""
	}
	if ev.SessionID != "" {
		s.sessionID = ev.SessionID
	}
	var parts []string
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			parts = append(parts, fmt.Sprintf("· sesión %s · modelo %s", ev.SessionID, ev.Model))
		}
	case "assistant":
		for _, c := range ev.Message.Content {
			switch c.Type {
			case "text":
				if t := strings.TrimSpace(c.Text); t != "" {
					parts = append(parts, t)
				}
			case "tool_use":
				parts = append(parts, "▶ "+c.Name+" "+toolSummary(c.Input))
			}
		}
	case "user":
		for _, c := range ev.Message.Content {
			if c.Type == "tool_result" && c.IsError {
				parts = append(parts, "  ⚠ la herramienta devolvió un error")
			}
		}
	case "result":
		s.isError = ev.IsError || ev.Subtype != "success"
		s.done, s.costUSD, s.durationMS, s.numTurns = true, ev.CostUSD, ev.DurationMS, ev.NumTurns
		if s.isError {
			s.lastError = ev.Subtype + " " + ev.Result
		}
		parts = append(parts, fmt.Sprintf("■ fin de turno (%s, %d turnos, $%.4f)", ev.Subtype, ev.NumTurns, ev.CostUSD))
	}
	if len(parts) == 0 {
		return "", false
	}
	// Multi-line text is emitted line by line so the panel can wrap it.
	lines := strings.Split(strings.Join(parts, "\n"), "\n")
	for _, l := range lines[:len(lines)-1] {
		s.hub.Line(PanelAgent, l)
	}
	return lines[len(lines)-1], true
}

// toolArgKeys are the tool inputs worth showing, with their console name.
var toolArgKeys = []struct{ input, name string }{
	{"command", "cmd"}, {"file_path", "file"}, {"path", "path"}, {"pattern", "pattern"}, {"description", "desc"},
}

// toolArg returns the most telling input of a tool call (its command, file,
// pattern…) on one line, and the name the console gives it.
func toolArg(input json.RawMessage) (name, value string) {
	var in map[string]any
	if json.Unmarshal(input, &in) != nil {
		return "", ""
	}
	for _, k := range toolArgKeys {
		if v, ok := in[k.input].(string); ok {
			v = strings.ReplaceAll(v, "\n", " ")
			if len(v) > 120 {
				v = v[:120] + "…"
			}
			return k.name, v
		}
	}
	return "", ""
}

func toolSummary(input json.RawMessage) string {
	_, v := toolArg(input)
	return v
}

// serverPrompt completes the prompt rendered by the server from a versioned
// template with the handoff path, which only the runner knows.
func serverPrompt(text, handoffPath string) string {
	return strings.ReplaceAll(text, "{{handoff_path}}", handoffPath)
}

func implementPrompt(action *contracts.RunnerAction, handoffPath string) string {
	var b strings.Builder
	b.WriteString("You are the implementer agent of the ForgeArrAI platform, working in a git worktree on branch ")
	b.WriteString(action.Workspace.Branch)
	b.WriteString(".\n\n")
	if u := action.Agent.Unit; u != nil {
		writeUnitPrompt(&b, action.Agent)
	} else {
		b.WriteString("## Specification\n\n")
		b.WriteString(action.Agent.Spec)
		b.WriteString("\n\n")
	}
	writeContextRepos(&b, action.Workspace.ContextRepos)
	b.WriteString(deliveryRules(action, handoffPath))
	return b.String()
}

func fixPrompt(action *contracts.RunnerAction, handoffPath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The platform ran the tests on your delivered commit %s and they FAILED. This is correction round %d of %d.\n\n",
		action.Agent.TestedCommit, action.Round, action.MaxCorrections)
	b.WriteString("## Test diagnostic\n\n```\n")
	b.WriteString(action.Agent.Diagnostics)
	b.WriteString("\n```\n\n")
	if len(action.Agent.PreviousHandoff) > 0 {
		b.WriteString("## Your previous handoff\n\n```json\n")
		b.Write(action.Agent.PreviousHandoff)
		b.WriteString("\n```\n\n")
	}
	b.WriteString("Fix the cause of the failure without weakening or deleting the tests, unless the specification requires it.\n\n")
	if u := action.Agent.Unit; u != nil {
		fmt.Fprintf(&b, "You are still on unit %d/%d (%s): fix it without starting later units.\n\n", u.Index, u.Total, u.Title)
	}
	b.WriteString(deliveryRules(action, handoffPath))
	return b.String()
}

func deliveryRules(action *contracts.RunnerAction, handoffPath string) string {
	return fmt.Sprintf(`## Delivery rules

1. Work only inside the current directory. Do not switch branches, rebase or push.
2. When you are done, commit all your changes on the current branch with git. The working tree must be clean afterwards (no uncommitted or untracked files).
3. Then write the handoff as a JSON object to this absolute path (outside the repository): %s
   Fields: "summary" (what you did), "commit" (the full sha of HEAD after your commit), "files_changed" (array of paths), "notes" (risks, open points),
   "report_md" (the implementation report in Markdown, written for the person who reviews the delivery, in the language of the specification, with exactly these sections:
   "## Resumen", "## Cambios" (files and components), "## Decisiones y desviaciones respecto al plan", "## Verificación" (tests and commands you ran, with their result)
   and "## Pendientes y riesgos"; the platform adds the links to the branch and the run).
   The same path is in the environment variable FORGE_HANDOFF_PATH.
4. After writing the handoff, end your turn. Do not wait for the tests: the platform runs them on your commit (command: %s) and will come back to you in this same session if they fail.
`, handoffPath, strings.Join(action.Agent.TestCommand, " "))
}

// writeContextRepos lists the docs and specs repositories of the notebook,
// which the agent may read but must not change.
func writeContextRepos(b *strings.Builder, repos []contracts.ContextRepo) {
	if len(repos) == 0 {
		return
	}
	b.WriteString("## Context repositories\n\nThe notebook of this task also has these repositories. Read them if you need to (clone them outside the current directory); do not change them.\n\n")
	for _, r := range repos {
		fmt.Fprintf(b, "- %s: %s (branch %s)", r.Role, r.URL, r.Branch)
		if r.Label != "" {
			fmt.Fprintf(b, " — %s", r.Label)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
}
