package runner

import "fmt"

// claudeFamily is Claude Code. In read-only mode (planner and elaboration)
// the argv comes from args; the agent mode joins it in a later unit.
type claudeFamily struct {
	args func(sessionID string, resume bool) []string
}

func newClaudeReadOnlyFamily(args func(sessionID string, resume bool) []string) Family {
	return &claudeFamily{args: args}
}

func (f *claudeFamily) Name() string    { return "claude" }
func (f *claudeFamily) CanResume() bool { return true }

func (f *claudeFamily) Bin(cfg *Config) string { return cfg.ClaudeBin }

func (f *claudeFamily) Render(w *Worker) func(string) (string, bool) {
	return (&claudeStream{hub: w.hub}).render
}

func (f *claudeFamily) Args(_ *Request, resume bool, sessionID string) []string {
	return f.args(sessionID, resume)
}

func (f *claudeFamily) NewTranscript() Transcript { return newClaudeTranscript() }

func (f *claudeFamily) Repair(_ *Request, err error) (string, bool) {
	return fmt.Sprintf(repairPrompt, err.Error()), true
}

func (f *claudeFamily) SessionLost(err string) bool { return missingAgentSession(err) }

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
