package runner

import (
	"context"
	"errors"
	"fmt"
	"time"

	"dor/pkg/contracts"
)

// claudeFamily is Claude Code in one of two modes. Read-only (planner and
// elaboration) takes its argv from args and answers with a structured
// output. Agent (executor, adversary and conflict resolver) works in a
// worktree: its argv, FORGE_HANDOFF_PATH and the limits of the task come
// from agentMode, and its output is the delivery the runner checks after it.
type claudeFamily struct {
	args  func(sessionID string, resume bool) []string
	agent *agentMode
}

func newClaudeReadOnlyFamily(args func(sessionID string, resume bool) []string) Family {
	return &claudeFamily{args: args}
}

// agentMode is what an invocation of Claude in agent mode adds to the argv
// and to the way it ends.
type agentMode struct {
	effortArgs  []string
	budgetArgs  []string
	toolArgs    []string
	extraArgs   []string // Config.ClaudeArgs
	handoffPath string
	enf         *contracts.AgentEnforcement
	// streams has one stream per invocation, in order: they render the CLI
	// and keep the metrics the outputs report.
	streams []*claudeStream
}

// newClaudeAgentFamily checks that the CLI can impose the limits of enf
// (nothing is run otherwise) and returns the family in agent mode.
func (w *Worker) newClaudeAgentFamily(ctx context.Context, effort, handoffPath string, enf *contracts.AgentEnforcement) (*claudeFamily, error) {
	m := &agentMode{handoffPath: handoffPath, enf: enf, extraArgs: w.cfg.ClaudeArgs}
	if effort != "" {
		m.effortArgs = effortArgs(w.claudeHelp(ctx), effort)
	}
	if enf != nil {
		help := w.claudeHelp(ctx)
		if err := checkEnforcement(help, enf); err != nil {
			return nil, err
		}
		m.budgetArgs, m.toolArgs = enforcementArgs(help, enf)
	}
	return &claudeFamily{agent: m}, nil
}

func (f *claudeFamily) Name() string    { return "claude" }
func (f *claudeFamily) CanResume() bool { return true }

func (f *claudeFamily) Bin(cfg *Config) string { return cfg.ClaudeBin }

func (f *claudeFamily) Render(w *Worker) func(string) (string, bool) {
	s := &claudeStream{hub: w.hub}
	if f.agent != nil {
		if enf := f.agent.enf; enf != nil {
			s.capUSD = enf.MaxBudgetUSD
		}
		f.agent.streams = append(f.agent.streams, s)
	}
	return s.render
}

func (f *claudeFamily) Args(req *Request, resume bool, sessionID string) []string {
	if f.agent == nil {
		return f.args(sessionID, resume)
	}
	// The prompt goes on stdin, as in the read-only mode.
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if resume {
		args = append(args, "--resume", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	args = append(args, f.agent.effortArgs...)
	args = append(args, f.agent.budgetArgs...)
	args = append(args, f.agent.extraArgs...)
	// The instructions of the Task: a resumed session does not keep them, so
	// every invocation carries them.
	if req.Instructions != "" {
		args = append(args, "--append-system-prompt", req.Instructions)
	}
	// Variadic flags last, so they do not swallow other arguments.
	return append(args, f.agent.toolArgs...)
}

func (f *claudeFamily) NewTranscript() Transcript { return newClaudeTranscript() }

func (f *claudeFamily) Repair(_ *Request, err error) (string, bool) {
	if f.agent != nil {
		// The delivery is checked by the runner after the call, and a
		// correction is a new round of the platform, not a turn here.
		return "", false
	}
	return fmt.Sprintf(repairPrompt, err.Error()), true
}

func (f *claudeFamily) SessionLost(err string) bool { return missingAgentSession(err) }

// Env, Limit and Finish make the agent mode a runControl; the read-only
// mode is not bounded by the family (its context already carries the limit).

func (f *claudeFamily) Env() []string {
	if f.agent == nil {
		return nil
	}
	return []string{"FORGE_HANDOFF_PATH=" + f.agent.handoffPath}
}

// Limit applies the time limit of the task to one invocation.
func (f *claudeFamily) Limit(ctx context.Context) (context.Context, context.CancelFunc) {
	if f.agent != nil && f.agent.enf != nil && f.agent.enf.TimeoutSeconds > 0 {
		return context.WithTimeout(ctx, time.Duration(f.agent.enf.TimeoutSeconds)*time.Second)
	}
	return ctx, func() {}
}

// Finish classifies the end of an invocation: a stop at the time limit or at
// the cost cap, a CLI that failed or one that reported an error.
func (f *claudeFamily) Finish(parent, runCtx context.Context, err error, elapsed time.Duration) error {
	if f.agent == nil {
		return err
	}
	s := f.agent.last()
	s.elapsedMS = elapsed.Milliseconds()
	enf := f.agent.enf
	if err != nil && parent.Err() == nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		s.killed = true
		return &deliveryError{"time_limit", fmt.Sprintf("the agent reached the time limit of the task (%ds) and was stopped%s", enf.TimeoutSeconds, s.spent())}
	}
	if enf != nil && enf.MaxBudgetUSD > 0 && s.budgetExhausted() {
		return &deliveryError{"budget_exhausted", fmt.Sprintf("the agent reached the cost cap of the invocation ($%g, an estimate of the CLI) and stopped%s", enf.MaxBudgetUSD, s.spent())}
	}
	if err != nil {
		if s.lastError != "" {
			return fmt.Errorf("%w (%s)", err, s.lastError)
		}
		return err
	}
	if s.isError {
		return fmt.Errorf("claude reported an error: %s", s.lastError)
	}
	return nil
}

// last is the stream of the latest invocation (an empty one before any).
func (m *agentMode) last() *claudeStream {
	if len(m.streams) == 0 {
		return &claudeStream{}
	}
	return m.streams[len(m.streams)-1]
}

// summary is the stream the outputs report from: that of the latest
// invocation, with the cost, turns and time of the earlier ones added (a
// resume that fell back to a new session spent on both).
func (m *agentMode) summary() *claudeStream {
	s := m.last()
	for _, e := range m.streams[:max(len(m.streams)-1, 0)] {
		s.elapsedMS += e.elapsedMS
		if e.done {
			s.costUSD += e.costUSD
			s.numTurns += e.numTurns
			s.durationMS += e.durationMS
		}
	}
	return s
}

func (t *claudeTranscript) spoke() bool { return t.sawAssistant }
func (t *claudeTranscript) failed() bool {
	return t.last == nil || t.last.IsError
}
func (t *claudeTranscript) finalSession() string {
	if t.last != nil {
		return t.last.SessionID
	}
	return ""
}
func (t *claudeTranscript) account(acc *metricsAcc, label string) { acc.addClaude(label, t) }
