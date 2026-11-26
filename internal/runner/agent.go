package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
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

// confirmInstructions adds to a delivery error the hash of the instructions
// the CLI ran with, so that the server records them on the failed call. sha is
// empty when it did not run with any.
func confirmInstructions(err error, sha string, durationMS int64) error {
	if sha == "" {
		return err
	}
	var me *meteredError
	if errors.As(err, &me) {
		me.metrics.InstructionsSha256 = sha
		return err
	}
	var de *deliveryError
	if errors.As(err, &de) {
		return &meteredError{de, &contracts.FailureMetrics{DurationMS: durationMS, InstructionsSha256: sha}}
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
		dir := filepath.Join(executionDir(w.cfg.Workdir, action.ExecutionID), "worktree")
		if ws := action.Workspace; ws != nil && ws.StoryBranch && ws.Task != nil {
			dir = filepath.Join(taskDir(w.cfg.Workdir, action.ExecutionID, ws.Task.Index), "worktree")
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			return contracts.AgentOutput{}, &deliveryError{"workspace", "recovery requires the original worktree; restore it on the owner runner"}
		}
	}
	tw, err := prepareExecutionWorkspace(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.ExecutionID, action.Workspace)
	if err != nil {
		return contracts.AgentOutput{}, workspaceError(err)
	}
	dir := tw.dir
	if tw.task() {
		// The prompt names the branch of the task, which the server may
		// not know yet.
		ws, u := *action.Workspace, *action.Workspace.Task
		u.Branch, ws.Task = tw.branch, &u
		a := *action
		a.Workspace = &ws
		action = &a
	}
	if !spec.Recovery && spec.ResetTo != "" && !spec.Resume && action.Attempt == 1 {
		// A task replanned after a redesign starts over on the last
		// green commit.
		if err := resetWorktree(ctx, dir, action.ExecutionID, spec.ResetTo); err != nil {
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
		if spec.TaskBase != "" {
			base = spec.TaskBase
		}
		if _, err := git(ctx, dir, "merge-base", "--is-ancestor", base, "HEAD"); err != nil {
			return contracts.AgentOutput{}, &deliveryError{"workspace", "recovery HEAD diverged from the saved progress; changes preserved"}
		}
	}
	// A task starts where the previous one ended green (or, for the first
	// one, at HEAD before the agent runs); its commits are squashed on it.
	taskBase := spec.TaskBase
	if spec.Task != nil && taskBase == "" {
		taskBase = before
	}
	// Only the step that starts the task runs on its base; later steps of the
	// flow (a style agent, an adversary) run on the latest commit.
	startsTask := action.InputGitCommit == "" || action.InputGitCommit == spec.TaskBase
	if !spec.Recovery && spec.Task != nil && !spec.Resume && action.Attempt == 1 && spec.TaskBase != "" && startsTask && !sameCommit(before, spec.TaskBase) {
		return contracts.AgentOutput{}, &deliveryError{"workspace", fmt.Sprintf("worktree HEAD %s is not the base of the task %s", before, spec.TaskBase)}
	}

	name := fmt.Sprintf("handoff-r%d-a%d.json", action.Round, action.Attempt)
	if spec.Task != nil {
		name = fmt.Sprintf("handoff-u%d-r%d-a%d.json", spec.Task.Index, action.Round, action.Attempt)
	}
	if spec.Recovery {
		name = action.ID + "-" + name
	}
	handoffPath := filepath.Join(executionDir(w.cfg.Workdir, action.ExecutionID), name)
	_ = os.Remove(handoffPath)
	// What a resumed session is sent (delta) and what a new one is (full):
	// the whole specification, plus the feedback when the step is a correction.
	full := implementPrompt(action, handoffPath)
	delta := full
	switch {
	case spec.Prompt != "":
		delta = withOutputRules(serverPrompt(spec.Prompt, handoffPath), spec, handoffPath)
		if tw.task() {
			delta += "\n\n" + taskBranchRules
		}
		if spec.Resume {
			// A pinned correction (or reply) holds only the feedback: a new
			// session also needs the specification.
			full += lostSessionNote + delta
		} else {
			full = delta
		}
	case spec.Resume && spec.HumanReply != "":
		delta = replyPrompt(action, handoffPath)
		full += lostSessionNote + delta
	case spec.Resume:
		delta = fixPrompt(action, handoffPath)
		full += lostSessionNote + delta
	}
	if spec.Recovery {
		status, statusErr := dirtyFiles(ctx, dir)
		if statusErr != nil {
			return contracts.AgentOutput{}, workspaceError(statusErr)
		}
		recovery := implementPrompt(action, handoffPath) + "\n\nOriginal pinned step prompt:\n" + delta +
			"\n\nRECOVERY of failed execution. Continue ONLY the current step/task. Completed tasks and their tests remain valid. Inspect staged, unstaged and untracked work and partial commits before editing. Preserve that work; do not reset, clean, discard or redo completed tasks. Finish and validate the partial implementation.\nCurrent HEAD: " + before + "\nWorktree status:\n" + status
		recovery += "\nIf the preserved commits already complete this step/task, validate them and write a fresh handoff at the requested path naming the current HEAD. In recovery a new commit is not required when HEAD already advances the saved step/task base; do not create an empty commit merely to deliver."
		// The recovery prompt already carries the whole context.
		full, delta = recovery, recovery
		runnerEvent(sink, map[string]any{"msg": "Recuperación: se conserva el trabajo parcial en " + before, "recovery": true, "head": before, "worktree_status": status, "session_id": spec.SessionID})
	}
	logPath := filepath.Join(w.cfg.Workdir, "logs", fmt.Sprintf("%s-a%d.agent.jsonl", action.ID, action.Attempt))
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return contracts.AgentOutput{}, err
	}
	logFile, err := os.Create(logPath)
	if err != nil {
		return contracts.AgentOutput{}, err
	}
	defer logFile.Close()

	instructions, instructionsSha := "", ""
	if spec.Instructions != nil {
		path, system, err := writeInstructions(w.cfg.Workdir, action.ExecutionID, spec.Instructions)
		if err != nil {
			return contracts.AgentOutput{}, &deliveryError{"workspace", err.Error()}
		}
		instructions, instructionsSha = system, spec.Instructions.Sha256()
		runnerEvent(sink, map[string]any{"msg": "Instrucciones de la Task en " + path, "instructions_path": path, "instructions_sha256": instructionsSha})
	}

	verb := "implementación"
	switch {
	case spec.HumanReply != "":
		verb = "reanudación con la respuesta"
	case spec.Resume:
		verb = "corrección"
	}
	w.hub.Line(PanelAgent, "")
	stream, res, err := w.invokeAgent(ctx, agentCall{
		instructions: instructions, dir: dir, model: spec.Model, effort: spec.Effort, sessionID: spec.SessionID,
		// A retried first attempt continues the session it already created.
		resume: spec.Resume || action.Attempt > 1, delta: delta, full: full,
		handoffPath: handoffPath, log: logFile, sink: sink, enforcement: spec.Enforcement, baseCommit: before,
		header: func(label, sessionID string) string {
			if label == "main" {
				return agentHeader(verb, action)
			}
			return fmt.Sprintf("━━ %s · nueva sesión %s", verb, short(sessionID))
		},
		event: map[string]any{"invocation": action.StepID + "-" + fmt.Sprint(action.Round), "effort": spec.Effort, "unit": taskLabel(spec.Task)},
	})
	invocation := &res.Invocation
	// Whatever fails from here on, the CLI has run and spent: its metrics go
	// with the failure.
	// A failure confirms the instructions too, once the CLI ran with them.
	applied := ""
	if res.Started {
		applied = instructionsSha
	}
	started := stream.elapsedMS
	defer func() { retErr = confirmInstructions(metered(retErr, stream), applied, started) }()
	sessionID := stream.sessionID
	if sessionID == "" {
		sessionID = cmp.Or(res.SessionID, spec.SessionID)
	}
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
				if spec.Task != nil {
					stream.taskBase = taskBase
				}
			}
			return contracts.AgentOutput{}, de
		}
		if temporaryUsageLimit(err.Error()) {
			return contracts.AgentOutput{}, &deliveryError{"provider_usage_limit", "Límite temporal del proveedor. Espera al restablecimiento indicado y reanuda manualmente; el avance se conserva. " + err.Error()}
		}
		return contracts.AgentOutput{}, &deliveryError{"agent_failed", err.Error()}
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
		out := contracts.AgentOutput{Outcome: contracts.OutcomeNeedsHuman, Commit: after, SessionID: sessionID, Handoff: record(after), LogsRef: logPath, NeedsHuman: ask, StoryBranch: tw.storyBranch, TaskBranch: tw.taskBranch, Invocation: invocation, InstructionsSha256: instructionsSha}
		if spec.Task != nil {
			out.TaskBase = taskBase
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
	// with the saved step/task base, never with the invocation's starting HEAD.
	recoveryBase := action.InputGitCommit
	if spec.Task != nil {
		recoveryBase = spec.TaskBase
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
	// One commit per task: the commits of the task are squashed into one on
	// top of its base, and the handoff names the new commit. A task on a
	// branch of its own keeps its commits: it is published as one commit.
	if spec.Task != nil && (after != before || (!reviewer && recoveredCommit)) && !tw.task() {
		squashed, err := squashTask(ctx, dir, taskBase)
		if err != nil {
			return contracts.AgentOutput{}, err
		}
		after = squashed
	}
	normalized := record(after)
	if spec.Task != nil {
		_ = os.WriteFile(handoffPath, normalized, 0o644)
	}

	w.hub.Line(PanelAgent, fmt.Sprintf("✔ entrega: commit %s — %s", short(after), h.Summary))
	runnerEvent(sink, map[string]any{"delivery_status": "accepted", "commit": after, "msg": fmt.Sprintf("Entrega aceptada por el runner: commit %s — %s", short(after), h.Summary)})
	out := contracts.AgentOutput{Outcome: contracts.OutcomeDelivered, Commit: after, SessionID: sessionID, Handoff: normalized, LogsRef: logPath, Findings: findings, StoryBranch: tw.storyBranch, TaskBranch: tw.taskBranch, Invocation: invocation, InstructionsSha256: instructionsSha}
	if spec.Task != nil {
		out.TaskBase = taskBase
	}
	if stream.done {
		out.CostUSD, out.DurationMS, out.NumTurns = &stream.costUSD, &stream.durationMS, &stream.numTurns
		out.ModelUsage, out.Usage, out.ModelsUsed, out.Delegations, out.SubagentModels = stream.modelUsage, stream.usage, stream.models, stream.delegations, stream.subagentModels
	}
	return out, nil
}

// agentCall is one logical call to Claude in agent mode: the executor, the
// adversary or the conflict resolver in their worktree.
type agentCall struct {
	dir, model, effort string
	sessionID          string
	// resume asks to continue sessionID with delta; a new session, or one
	// that fell back, gets full.
	resume      bool
	delta, full string
	handoffPath string
	log         *os.File
	sink        *eventSink
	enforcement *contracts.AgentEnforcement
	header      func(label, sessionID string) string
	event       map[string]any
	baseCommit  string
	// instructions are appended to the system prompt of the CLI.
	instructions string
}

// invokeAgent runs the call through Invoke. The stream it returns holds the
// session id and the metrics of the CLI, added up over the invocations; it
// is never nil. A non-nil error is a delivery error (a limit, a CLI that
// cannot impose the controls of the task) or the failure of the CLI.
func (w *Worker) invokeAgent(ctx context.Context, c agentCall) (*claudeStream, Outcome, error) {
	fam, err := w.newClaudeAgentFamily(ctx, c.effort, c.handoffPath, c.enforcement)
	if err != nil {
		return &claudeStream{hub: w.hub}, Outcome{}, err
	}
	res, err := w.Invoke(ctx, c.sink, Request{
		Family: fam, Model: c.model, Dir: c.dir, Base: c.baseCommit, Log: c.log,
		Instructions: c.instructions, SessionID: c.sessionID, WantResume: c.resume, DeltaPrompt: c.delta, FullPrompt: c.full,
		Acc: &metricsAcc{start: time.Now()}, Event: c.event, Header: c.header,
		Parse: func(Transcript) (bool, error) { return false, nil },
	})
	return fam.agent.summary(), res, err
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
	// (see commitWIP) and taskBase the base of its task.
	wipCommit string
	taskBase  string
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
	branch, ownBranch := action.Workspace.Branch, action.Workspace.Task != nil
	if ownBranch {
		branch = action.Workspace.Task.Branch
	}
	b.WriteString("You are the implementer agent of the ForgeArrAI platform, working in a git worktree on branch ")
	b.WriteString(branch)
	b.WriteString(".\n\n")
	if u := action.Agent.Task; u != nil {
		writeTaskPrompt(&b, action.Agent, ownBranch)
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
	if u := action.Agent.Task; u != nil {
		fmt.Fprintf(&b, "You are still on task %d/%d (%s): fix it without starting later tasks.\n\n", u.Index, u.Total, u.Title)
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
	if u := action.Agent.Task; u != nil {
		fmt.Fprintf(&b, " You are still on task %d/%d (%s): finish it without starting later tasks.", u.Index, u.Total, u.Title)
	}
	b.WriteString("\n\n")
	b.WriteString(deliveryRules(action, handoffPath))
	return b.String()
}

func deliveryRules(action *contracts.RunnerAction, handoffPath string) string {
	rules := baseDeliveryRules(action, handoffPath) + "\n" + needsHumanRules(handoffPath)
	if action.Workspace != nil && action.Workspace.Task != nil {
		rules += "\n" + taskBranchRules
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
   Fields: "summary" (required, not empty: what you built, the new contracts or decisions the next tasks must know, and any deviation from the specification; the next agents read only this), "commit" (the full sha of HEAD after your commit), "files_changed" (array of paths), "notes" (risks, open points),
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

// taskBranchRules tell an agent on the branch of a task what the runner
// checks after it (see refGuard).
const taskBranchRules = `## Branches

You work on the branch of this task only. Do not create, move or delete any other branch (the branch of the story and the target branch least of all), do not fetch or push, and do not change the remotes: the platform checks it after you, puts them back and rejects the delivery.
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
			WIPCommit: s.wipCommit, TaskBase: s.taskBase, Delegations: s.delegations, SubagentModels: s.subagentModels}
	}
	if s.elapsedMS == 0 {
		return nil
	}
	m := &contracts.FailureMetrics{DurationMS: s.elapsedMS, WIPCommit: s.wipCommit, TaskBase: s.taskBase, Delegations: s.delegations, SubagentModels: s.subagentModels}
	if s.killed {
		// Killed before it reported a cost: the circuit counts the cap.
		m.CostCapUSD = s.capUSD
	}
	return m
}

// commitWIP commits what an agent cut at a limit of its budget left in the
// worktree, as work in progress on its branch, and returns the commit the
// worktree is left at ("" if git fails). The squash of the task, or its
// publication, folds the WIP commit into the delivery.
func (w *Worker) commitWIP(ctx context.Context, dir, stepID, kind string) string {
	if dirty, err := dirtyFiles(ctx, dir); err == nil && dirty != "" {
		_, err = git(ctx, dir, "add", "-A")
		if err == nil {
			_, err = git(ctx, dir, "commit", "--quiet", "--no-verify", "-m", fmt.Sprintf("wip(%s): stopped by the budget of the task (%s)", stepID, kind))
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

// lostSessionNote introduces the feedback on a new session that replaces the
// one of the step: it has the specification but not the conversation.
const lostSessionNote = "\n\n## Earlier work on this step\n\nThe session that did the earlier work is not available, so you start from the specification above. The worktree keeps what was delivered so far: inspect git log and git status before editing. What follows is the platform's feedback on that work.\n\n"
