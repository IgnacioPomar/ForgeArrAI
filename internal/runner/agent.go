package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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

// meteredError is a delivery error of an agent invocation that ran: the
// metrics of the run travel with the failure to the server.
type meteredError struct {
	*deliveryError
	metrics *contracts.FailureMetrics
}

func (e *meteredError) Unwrap() error { return e.deliveryError }

// metered attaches the metrics of the stream, when the CLI ran, to err.
func metered(err error, s *claudeStream) error {
	var de *deliveryError
	if s == nil || !errors.As(err, &de) {
		return err
	}
	if m := s.failureMetrics(); m != nil {
		return &meteredError{de, m}
	}
	return err
}

// handoff is the structured delivery the agent writes. Extra fields are kept.
type handoff struct {
	Summary      string   `json:"summary"`
	Commit       string   `json:"commit"`
	FilesChanged []string `json:"files_changed"`
	Notes        string   `json:"notes"`
	ReportMD     string   `json:"report_md,omitempty"`
	// Outcome is "needs_human" when the agent stops to ask something (then
	// Questions or Redesign says what); empty or "delivered" otherwise.
	Outcome   string                     `json:"outcome,omitempty"`
	Questions []string                   `json:"questions,omitempty"`
	Redesign  *contracts.RedesignRequest `json:"redesign_request,omitempty"`
	// Findings of a step with output "findings"; nil when absent.
	Findings *[]contracts.Finding `json:"findings,omitempty"`
}

// parseHandoff reads the handoff of an agent: the typed fields and the
// whole object, which is kept as it is.
func parseHandoff(raw []byte) (handoff, map[string]any, error) {
	var h handoff
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return h, nil, errors.New("handoff is not a JSON object")
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return h, nil, fmt.Errorf("handoff has a malformed field: %v", err)
	}
	return h, obj, nil
}

// needsHuman validates the request of an agent that stops to ask the human:
// exactly one of non-empty questions or a redesign with reason and proposal.
func (h handoff) needsHuman() (*contracts.NeedsHuman, error) {
	var questions []string
	for _, q := range h.Questions {
		if q = strings.TrimSpace(q); q != "" {
			questions = append(questions, q)
		}
	}
	redesign := h.Redesign
	switch {
	case len(questions) > 0 && redesign != nil:
		return nil, errors.New("needs_human carries questions or a redesign_request, not both")
	case len(questions) > 0:
		return &contracts.NeedsHuman{Questions: questions}, nil
	case redesign != nil:
		reason, proposal := strings.TrimSpace(redesign.Reason), strings.TrimSpace(redesign.Proposal)
		if reason == "" || proposal == "" {
			return nil, errors.New("redesign_request needs a reason and a proposal")
		}
		return &contracts.NeedsHuman{Redesign: &contracts.RedesignRequest{Reason: reason, Proposal: proposal}}, nil
	}
	return nil, errors.New("needs_human needs questions or a redesign_request")
}

// validFindings checks the findings of an adversary: the key must be there
// (an empty list means "nothing found"), each one with a known severity and
// a title. Severities are normalized to lower case.
func (h handoff) validFindings() ([]contracts.Finding, error) {
	if h.Findings == nil {
		return nil, errors.New(`handoff needs a "findings" array (empty when nothing was found)`)
	}
	out := make([]contracts.Finding, 0, len(*h.Findings))
	for i, f := range *h.Findings {
		f.Severity = strings.ToLower(strings.TrimSpace(f.Severity))
		f.Title = strings.TrimSpace(f.Title)
		if !slices.Contains(findingSeverities, f.Severity) {
			return nil, fmt.Errorf("finding %d has severity %q; expected one of %s", i+1, f.Severity, strings.Join(findingSeverities, ", "))
		}
		if f.Title == "" {
			return nil, fmt.Errorf("finding %d has no title", i+1)
		}
		out = append(out, f)
	}
	return out, nil
}

var findingSeverities = []string{"blocker", "should", "nit"}

// runAgent runs one agent intervention (implementation or correction) and
// validates its delivery: a new or recovered commit on the task branch, a
// clean worktree and a handoff whose commit is HEAD. Output on stdout is never parsed to
// detect a delivery.
func (w *Worker) runAgent(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (_ contracts.AgentOutput, retErr error) {
	defer func() {
		var de *deliveryError
		if errors.As(retErr, &de) && de.kind == "agent_delivery_invalid" {
			runnerEvent(sink, map[string]any{"delivery_status": "rejected", "error_kind": de.kind, "msg": "Entrega rechazada por el runner: " + de.msg})
		}
	}()
	spec := action.Agent
	if spec.Recovery {
		// A missing checkout must never silently become a fresh implementation.
		dir := filepath.Join(w.cfg.Workdir, "tasks", action.TaskID, "worktree")
		if ws := action.Workspace; ws != nil && ws.IdeaBranch && ws.Unit != nil {
			dir = filepath.Join(w.cfg.Workdir, "tasks", action.TaskID, "units", strconv.Itoa(ws.Unit.Index), "worktree")
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			return contracts.AgentOutput{}, &deliveryError{"workspace", "recovery requires the original worktree; restore it on the owner runner"}
		}
	}
	tw, err := prepareTaskWorkspace(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.TaskID, action.Workspace)
	if err != nil {
		return contracts.AgentOutput{}, workspaceError(err)
	}
	dir := tw.dir
	if tw.unit() {
		// The prompt names the branch of the unit, which the server may
		// not know yet.
		ws, u := *action.Workspace, *action.Workspace.Unit
		u.Branch, ws.Unit = tw.branch, &u
		a := *action
		a.Workspace = &ws
		action = &a
	}
	if !spec.Recovery && spec.ResetTo != "" && !spec.Resume && action.Attempt == 1 {
		// A unit replanned after a redesign starts over on the last
		// green commit.
		if err := resetWorktree(ctx, dir, action.TaskID, spec.ResetTo); err != nil {
			return contracts.AgentOutput{}, &deliveryError{"workspace", err.Error()}
		}
		w.hub.Line(PanelAgent, "↺ rediseño: el worktree vuelve a "+short(spec.ResetTo))
	}
	before, err := headCommit(ctx, dir)
	if err != nil {
		return contracts.AgentOutput{}, &deliveryError{"workspace", err.Error()}
	}
	if !spec.Recovery && spec.Resume && spec.TestedCommit != "" && !sameCommit(before, spec.TestedCommit) {
		return contracts.AgentOutput{}, &deliveryError{"workspace", fmt.Sprintf("worktree HEAD %s is not the tested commit %s", before, spec.TestedCommit)}
	}
	if spec.Recovery {
		branch, branchErr := git(ctx, dir, "symbolic-ref", "--short", "HEAD")
		if branchErr != nil || branch != tw.branch {
			return contracts.AgentOutput{}, &deliveryError{"workspace", "recovery worktree is on another branch; changes preserved"}
		}
		base := action.InputGitCommit
		if spec.UnitBase != "" {
			base = spec.UnitBase
		}
		if _, err := git(ctx, dir, "merge-base", "--is-ancestor", base, "HEAD"); err != nil {
			return contracts.AgentOutput{}, &deliveryError{"workspace", "recovery HEAD diverged from the saved progress; changes preserved"}
		}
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
	if !spec.Recovery && spec.Unit != nil && !spec.Resume && action.Attempt == 1 && spec.UnitBase != "" && startsUnit && !sameCommit(before, spec.UnitBase) {
		return contracts.AgentOutput{}, &deliveryError{"workspace", fmt.Sprintf("worktree HEAD %s is not the base of the unit %s", before, spec.UnitBase)}
	}

	name := fmt.Sprintf("handoff-r%d-a%d.json", action.Round, action.Attempt)
	if spec.Unit != nil {
		name = fmt.Sprintf("handoff-u%d-r%d-a%d.json", spec.Unit.Index, action.Round, action.Attempt)
	}
	if spec.Recovery {
		name = action.ID + "-" + name
	}
	handoffPath := filepath.Join(w.cfg.Workdir, "tasks", action.TaskID, name)
	_ = os.Remove(handoffPath)
	prompt := implementPrompt(action, handoffPath)
	switch {
	case spec.Prompt != "":
		prompt = withOutputRules(serverPrompt(spec.Prompt, handoffPath), spec, handoffPath)
		if tw.unit() {
			prompt += "\n\n" + unitBranchRules
		}
	case spec.Resume && spec.HumanReply != "":
		prompt = replyPrompt(action, handoffPath)
	case spec.Resume:
		prompt = fixPrompt(action, handoffPath)
	}
	if spec.Recovery {
		status, statusErr := dirtyFiles(ctx, dir)
		if statusErr != nil {
			return contracts.AgentOutput{}, workspaceError(statusErr)
		}
		prompt = implementPrompt(action, handoffPath) + "\n\nOriginal pinned step prompt:\n" + prompt +
			"\n\nRECOVERY of failed execution. Continue ONLY the current step/unit. Completed units and their tests remain valid. Inspect staged, unstaged and untracked work and partial commits before editing. Preserve that work; do not reset, clean, discard or redo completed units. Finish and validate the partial implementation.\nCurrent HEAD: " + before + "\nWorktree status:\n" + status
		prompt += "\nIf the preserved commits already complete this step/unit, validate them and write a fresh handoff at the requested path naming the current HEAD. In recovery a new commit is not required when HEAD already advances the saved step/unit base; do not create an empty commit merely to deliver."
		runnerEvent(sink, map[string]any{"msg": "Recuperación: se conserva el trabajo parcial en " + before, "recovery": true, "head": before, "worktree_status": status, "session_id": spec.SessionID})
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
	switch {
	case spec.HumanReply != "":
		verb = "reanudación con la respuesta"
	case spec.Resume:
		verb = "corrección"
	}
	w.hub.Line(PanelAgent, "")
	w.hub.Line(PanelAgent, agentHeader(verb, action))

	runnerEvent(sink, map[string]any{"invocation": action.StepID + "-" + fmt.Sprint(action.Round), "session_id": spec.SessionID, "resume": resume, "model": spec.Model, "effort": spec.Effort, "unit": unitLabel(spec.Unit), "dir": dir, "base_commit": before})
	stream, err := w.runClaude(ctx, dir, spec.SessionID, spec.Model, spec.Effort, resume, prompt, handoffPath, logFile, sink, spec.Enforcement)
	// Only a positively identified missing provider session permits a fresh one.
	// Usage limits and arbitrary failures never trigger an automatic invocation.
	if spec.Recovery && err != nil && missingAgentSession(err.Error()) && ctx.Err() == nil {
		runnerEvent(sink, map[string]any{"msg": "Sesión original inexistente: se abre otra con el contexto de recuperación completo", "recovery_session_fallback": true, "reason": err.Error()})
		stream, err = w.runClaude(ctx, dir, newSessionID(), spec.Model, spec.Effort, false, prompt, handoffPath, logFile, sink, spec.Enforcement)
	}
	// Whatever fails from here on, the CLI has run and spent: its metrics go
	// with the failure.
	defer func() { retErr = metered(retErr, stream) }()
	sessionID := stream.sessionID
	if tw.guard != nil {
		// Whatever the agent did, it must not have touched other refs.
		if gerr := tw.guard.check(); gerr != nil {
			w.hub.Line(PanelAgent, "✖ "+gerr.Error())
			return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", gerr.Error()}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return contracts.AgentOutput{}, ctx.Err()
		}
		var de *deliveryError
		if errors.As(err, &de) {
			if de.kind == "budget_exhausted" || de.kind == "time_limit" {
				// The task pauses until a person extends the budget: what
				// the agent left is committed, so that its session resumes
				// there.
				stream.wipCommit = w.commitWIP(ctx, dir, action.StepID, de.kind)
				if spec.Unit != nil {
					stream.unitBase = unitBase
				}
			}
			return contracts.AgentOutput{}, de
		}
		if temporaryUsageLimit(err.Error()) {
			return contracts.AgentOutput{}, &deliveryError{"provider_usage_limit", "Límite temporal del proveedor. Espera al restablecimiento indicado y reanuda manualmente; el avance se conserva. " + err.Error()}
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
	raw, readErr := os.ReadFile(handoffPath)
	h, obj, parseErr := parseHandoff(raw)
	record := func(commit string) json.RawMessage {
		obj["commit"] = commit
		normalized, _ := json.Marshal(obj)
		return normalized
	}

	// An agent that stops to ask the human delivers nothing: the commit and
	// the clean tree are not required, only a well-formed request.
	if readErr == nil && parseErr == nil && h.Outcome == contracts.OutcomeNeedsHuman {
		ask, err := h.needsHuman()
		if err != nil {
			return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", err.Error()}
		}
		w.hub.Line(PanelAgent, "⏸ el agente necesita a una persona: "+needsHumanLine(ask))
		out := contracts.AgentOutput{Outcome: contracts.OutcomeNeedsHuman, Commit: after, SessionID: sessionID, Handoff: record(after), LogsRef: logPath, NeedsHuman: ask, IdeaBranch: tw.ideaBranch, UnitBranch: tw.unitBranch}
		if spec.Unit != nil {
			out.UnitBase = unitBase
		}
		if stream.done {
			out.CostUSD, out.DurationMS, out.NumTurns = &stream.costUSD, &stream.durationMS, &stream.numTurns
			out.ModelUsage, out.Usage, out.ModelsUsed, out.Delegations, out.SubagentModels = stream.modelUsage, stream.usage, stream.models, stream.delegations, stream.subagentModels
		}
		return out, nil
	}

	// A step that outputs findings (an adversary) may find nothing to commit.
	reviewer := spec.Output == outputFindings
	// Recovery can deliver work committed before this invocation. Compare it
	// with the saved step/unit base, never with the invocation's starting HEAD.
	recoveryBase := action.InputGitCommit
	if spec.Unit != nil {
		recoveryBase = spec.UnitBase
	}
	recoveredCommit := spec.Recovery && recoveryBase != "" && !sameCommit(after, recoveryBase)
	if after == before && !reviewer && !recoveredCommit {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", "the agent did not create a new commit"}
	}
	if dirty, err := dirtyFiles(ctx, dir); err != nil || dirty != "" {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", "worktree has uncommitted changes after delivery:\n" + dirty}
	}
	if readErr != nil {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", "handoff not written to " + handoffPath}
	}
	if parseErr != nil {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", parseErr.Error()}
	}
	if strings.TrimSpace(h.Summary) == "" || !sameCommit(after, h.Commit) {
		return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", fmt.Sprintf("handoff needs a summary and commit %s (got %q)", after, h.Commit)}
	}
	var findings []contracts.Finding
	if reviewer {
		if findings, err = h.validFindings(); err != nil {
			return contracts.AgentOutput{}, &deliveryError{"agent_delivery_invalid", err.Error()}
		}
	}
	// One commit per unit: the commits of the unit are squashed into one on
	// top of its base, and the handoff names the new commit. A unit on a
	// branch of its own keeps its commits: it is published as one commit.
	if spec.Unit != nil && (after != before || (!reviewer && recoveredCommit)) && !tw.unit() {
		squashed, err := squashUnit(ctx, dir, unitBase)
		if err != nil {
			return contracts.AgentOutput{}, err
		}
		after = squashed
	}
	normalized := record(after)
	if spec.Unit != nil {
		_ = os.WriteFile(handoffPath, normalized, 0o644)
	}

	w.hub.Line(PanelAgent, fmt.Sprintf("✔ entrega: commit %s — %s", short(after), h.Summary))
	runnerEvent(sink, map[string]any{"delivery_status": "accepted", "commit": after, "msg": fmt.Sprintf("Entrega aceptada por el runner: commit %s — %s", short(after), h.Summary)})
	out := contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: after, SessionID: sessionID, Handoff: normalized, LogsRef: logPath, Findings: findings, IdeaBranch: tw.ideaBranch, UnitBranch: tw.unitBranch}
	if spec.Unit != nil {
		out.UnitBase = unitBase
	}
	if stream.done {
		out.CostUSD, out.DurationMS, out.NumTurns = &stream.costUSD, &stream.durationMS, &stream.numTurns
		out.ModelUsage, out.Usage, out.ModelsUsed, out.Delegations, out.SubagentModels = stream.modelUsage, stream.usage, stream.models, stream.delegations, stream.subagentModels
	}
	return out, nil
}

// runClaude runs Claude Code headless in dir and streams its progress to the
// agent panel and to sink. The stream it returns holds the session id and the
// metrics reported by the CLI.
func (w *Worker) runClaude(ctx context.Context, dir, sessionID, model, effort string, resume bool, prompt, handoffPath string, log *os.File, sink *eventSink, enf *contracts.AgentEnforcement) (*claudeStream, error) {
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
	var budgetArgs, toolArgs []string
	if enf != nil {
		help := w.claudeHelp(ctx)
		if err := checkEnforcement(help, enf); err != nil {
			return &claudeStream{hub: w.hub}, err
		}
		budgetArgs, toolArgs = enforcementArgs(help, enf)
	}
	args = append(args, budgetArgs...)
	args = append(args, w.cfg.ClaudeArgs...)
	args = append(args, toolArgs...)

	// The time limit kills the process; the parent context tells a stop of
	// the runner from the limit.
	parent := ctx
	if enf != nil && enf.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(enf.TimeoutSeconds)*time.Second)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, w.cfg.ClaudeBin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "FORGE_HANDOFF_PATH="+handoffPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 15 * time.Second

	started := time.Now()
	stream := &claudeStream{hub: w.hub}
	if enf != nil {
		stream.capUSD = enf.MaxBudgetUSD
	}
	sink.AddPrompt("", prompt)
	stdout := &lineWriter{hub: w.hub, panel: PanelAgent, file: log, transform: stream.render, observe: func(line string) { sink.Add("claude", line) }}
	var stderr strings.Builder
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	stdout.Flush()
	stream.elapsedMS = time.Since(started).Milliseconds()
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		for _, line := range strings.Split(tail(msg, 4096), "\n") {
			w.hub.Line(PanelAgent, "stderr: "+line)
		}
	}
	if err != nil && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		stream.killed = true
		return stream, &deliveryError{"time_limit", fmt.Sprintf("the agent reached the time limit of the unit (%ds) and was stopped%s", enf.TimeoutSeconds, stream.spent())}
	}
	if enf != nil && enf.MaxBudgetUSD > 0 && stream.budgetExhausted() {
		return stream, &deliveryError{"budget_exhausted", fmt.Sprintf("the agent reached the cost cap of the invocation ($%g, an estimate of the CLI) and stopped%s", enf.MaxBudgetUSD, stream.spent())}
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
	// subtype, modelUsage and models are those of the last result event:
	// models are the keys of modelUsage, sorted.
	elapsedMS  int64   // measured by the runner
	capUSD     float64 // the cost cap the run was launched with
	killed     bool    // the process was killed at the time limit
	subtype    string
	modelUsage json.RawMessage
	usage      json.RawMessage
	models     []string
	// wipCommit is where the worktree was left after a run cut at a limit
	// (see commitWIP) and unitBase the base of its unit.
	wipCommit string
	unitBase  string
	// delegations counts the calls to the tools that launch subagents.
	delegations int
	// subagentModels are the models of the events of the subagents, sorted.
	subagentModels []string
}

type claudeEvent struct {
	Type       string          `json:"type"`
	Subtype    string          `json:"subtype"`
	SessionID  string          `json:"session_id"`
	Model      string          `json:"model"`
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	NumTurns   int             `json:"num_turns"`
	CostUSD    float64         `json:"total_cost_usd"`
	DurationMS int64           `json:"duration_ms"`
	ModelUsage json.RawMessage `json:"modelUsage"`
	Usage      json.RawMessage `json:"usage"`
	// ParentToolUseID marks the events of a subagent: the call of the
	// delegation tool that launched it.
	ParentToolUseID string `json:"parent_tool_use_id"`
	Message         struct {
		Model   string `json:"model"`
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
		if ev.ParentToolUseID != "" && ev.Message.Model != "" && !strings.HasPrefix(ev.Message.Model, "<") && !slices.Contains(s.subagentModels, ev.Message.Model) {
			// A subagent answered (not the synthetic messages of the CLI).
			s.subagentModels = append(s.subagentModels, ev.Message.Model)
			slices.Sort(s.subagentModels)
		}
		for _, c := range ev.Message.Content {
			switch c.Type {
			case "text":
				if t := strings.TrimSpace(c.Text); t != "" {
					parts = append(parts, t)
				}
			case "tool_use":
				if slices.Contains(contracts.DelegationTools, c.Name) {
					s.delegations++
				}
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
		s.subtype, s.modelUsage, s.usage, s.models = ev.Subtype, ev.ModelUsage, ev.Usage, modelNames(ev.ModelUsage)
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
	branch, ownBranch := action.Workspace.Branch, action.Workspace.Unit != nil
	if ownBranch {
		branch = action.Workspace.Unit.Branch
	}
	b.WriteString("You are the implementer agent of the ForgeArrAI platform, working in a git worktree on branch ")
	b.WriteString(branch)
	b.WriteString(".\n\n")
	if u := action.Agent.Unit; u != nil {
		writeUnitPrompt(&b, action.Agent, ownBranch)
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

// replyPrompt resumes the session of an agent that stopped to ask a person,
// with their response.
func replyPrompt(action *contracts.RunnerAction, handoffPath string) string {
	var b strings.Builder
	b.WriteString("You stopped to ask a person before going on. This is their response:\n\n")
	b.WriteString(strings.TrimSpace(action.Agent.HumanReply))
	b.WriteString("\n\nGo on from where you stopped, taking it into account.")
	if u := action.Agent.Unit; u != nil {
		fmt.Fprintf(&b, " You are still on unit %d/%d (%s): finish it without starting later units.", u.Index, u.Total, u.Title)
	}
	b.WriteString("\n\n")
	b.WriteString(deliveryRules(action, handoffPath))
	return b.String()
}

func deliveryRules(action *contracts.RunnerAction, handoffPath string) string {
	rules := baseDeliveryRules(action, handoffPath) + "\n" + needsHumanRules(handoffPath)
	if action.Workspace != nil && action.Workspace.Unit != nil {
		rules += "\n" + unitBranchRules
	}
	if action.Agent.Output == outputFindings {
		rules += "\n" + findingsRules
	}
	return rules
}

func baseDeliveryRules(action *contracts.RunnerAction, handoffPath string) string {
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

// unitBranchRules tell an agent on the branch of a unit what the runner
// checks after it (see refGuard).
const unitBranchRules = `## Branches

You work on the branch of this unit only. Do not create, move or delete any other branch (the branch of the idea and the target branch least of all), do not fetch or push, and do not change the remotes: the platform checks it after you, puts them back and rejects the delivery.
`

// outputFindings is AgentSpec.Output of an adversary.
const outputFindings = "findings"

// needsHumanRules tells the agent how to stop and ask instead of guessing.
func needsHumanRules(handoffPath string) string {
	return fmt.Sprintf(`## When you cannot go on

If you cannot continue without a decision from a person, do not guess: stop and write the handoff to %s with "outcome": "needs_human" and one of
- "questions": an array of strings, one concrete question each; or
- "redesign_request": {"reason": why the plan cannot be implemented as written, "proposal": how you would change it}.
A commit is not required in that case. The platform will resume this same session with the answer.
`, handoffPath)
}

// findingsRules is the output contract of an adversary.
const findingsRules = `## Output: findings

Besides "summary" and "commit" (the full sha of HEAD, even if you changed nothing), the handoff must carry "findings": an array (empty when you found nothing) of
{"severity": "blocker" | "should" | "nit", "title": short statement, "detail": why and how to fix it, "file": path}.
"blocker" breaks the specification or the build; "should" is a real defect or a missing test; "nit" is taste. Commit only if you changed files.
`

// withOutputRules completes a prompt rendered by the server with what the
// protocol of the runner needs and a template may have forgotten: where the
// handoff goes, how to ask a person and the format of the findings.
func withOutputRules(prompt string, spec *contracts.AgentSpec, handoffPath string) string {
	var b strings.Builder
	b.WriteString(prompt)
	add := func(s string) {
		b.WriteString("\n\n")
		b.WriteString(strings.TrimSpace(s))
		b.WriteString("\n")
	}
	if !strings.Contains(prompt, handoffPath) {
		add(fmt.Sprintf("## Handoff\n\nWrite the handoff as a JSON object to %s (also in $FORGE_HANDOFF_PATH) when you are done: \"summary\", \"commit\" (the full sha of HEAD), \"files_changed\", \"notes\".", handoffPath))
	}
	if !strings.Contains(prompt, contracts.OutcomeNeedsHuman) {
		add(needsHumanRules(handoffPath))
	}
	if spec.Output == outputFindings && !strings.Contains(prompt, `"severity"`) {
		add(findingsRules)
	}
	return b.String()
}

func needsHumanLine(n *contracts.NeedsHuman) string {
	if n.Redesign != nil {
		return "rediseño — " + n.Redesign.Reason
	}
	return strings.Join(n.Questions, " · ")
}

// modelNames lists the models of the modelUsage object of a result event.
func modelNames(raw json.RawMessage) []string {
	var mu map[string]json.RawMessage
	if json.Unmarshal(raw, &mu) != nil {
		return nil
	}
	out := make([]string, 0, len(mu))
	for m := range mu {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// budgetExhausted is a run that the CLI stopped at its cost cap.
func (s *claudeStream) budgetExhausted() bool { return s.subtype == "error_max_budget_usd" }

// spent is the cost the CLI reported, for the message of a stopped run; the
// failure of a work item carries no metrics.
func (s *claudeStream) spent() string {
	if !s.done {
		return ""
	}
	return fmt.Sprintf(" (coste notificado $%.4f)", s.costUSD)
}

// failureMetrics are the metrics of a run that failed after the CLI started:
// those of its result event, or only the time it ran when it was killed
// before reporting one.
func (s *claudeStream) failureMetrics() *contracts.FailureMetrics {
	if s.done {
		return &contracts.FailureMetrics{CostUSD: &s.costUSD, CostCapUSD: s.capUSD, DurationMS: s.durationMS, NumTurns: &s.numTurns, ModelUsage: s.modelUsage, Usage: s.usage, ModelsUsed: s.models,
			WIPCommit: s.wipCommit, UnitBase: s.unitBase, Delegations: s.delegations, SubagentModels: s.subagentModels}
	}
	if s.elapsedMS == 0 {
		return nil
	}
	m := &contracts.FailureMetrics{DurationMS: s.elapsedMS, WIPCommit: s.wipCommit, UnitBase: s.unitBase, Delegations: s.delegations, SubagentModels: s.subagentModels}
	if s.killed {
		// Killed before it reported a cost: the circuit counts the cap.
		m.CostCapUSD = s.capUSD
	}
	return m
}

// commitWIP commits what an agent cut at a limit of its budget left in the
// worktree, as work in progress on its branch, and returns the commit the
// worktree is left at ("" if git fails). The squash of the unit, or its
// publication, folds the WIP commit into the delivery.
func (w *Worker) commitWIP(ctx context.Context, dir, stepID, kind string) string {
	if dirty, err := dirtyFiles(ctx, dir); err == nil && dirty != "" {
		_, err = git(ctx, dir, "add", "-A")
		if err == nil {
			_, err = git(ctx, dir, "commit", "--quiet", "--no-verify", "-m", fmt.Sprintf("wip(%s): stopped by the budget of the unit (%s)", stepID, kind))
		}
		if err != nil {
			w.hub.Line(PanelAgent, "✖ commit WIP: "+err.Error())
		} else {
			w.hub.Line(PanelAgent, "⏸ trabajo en curso guardado en un commit WIP")
		}
	}
	head, err := headCommit(ctx, dir)
	if err != nil {
		return ""
	}
	return head
}
