package contracts

// Prompt kinds an invocation can send.
const (
	PromptSentFull  = "full"  // the whole context: latest state, phase prompt, questions, answers, notes
	PromptSentDelta = "delta" // only what is new since the session last spoke
)

// Invocation describes how the runner reached the provider for one action:
// which family, whether it resumed a session or fell back to a new one, and
// every CLI invocation it took. It is optional in every runner output; the
// older fields (ModeUsed, Fallback, Repaired, SessionID) are still filled.
type Invocation struct {
	Family          string           `json:"family"` // claude | codex
	SessionID       string           `json:"session_id,omitempty"`
	RequestedResume bool             `json:"requested_resume"`
	Resumed         bool             `json:"resumed"` // the result came from a resumed session
	Fallback        bool             `json:"fallback,omitempty"`
	FallbackReason  string           `json:"fallback_reason,omitempty"` // the legacy Fallback text
	SessionLost     bool             `json:"session_lost,omitempty"`    // the session did not exist
	Repaired        bool             `json:"repaired,omitempty"`
	PromptSent      string           `json:"prompt_sent,omitempty"` // PromptSentFull | PromptSentDelta
	Invocations     []InvocationStep `json:"invocations,omitempty"`
}

// InvocationStep is one CLI invocation of an action.
type InvocationStep struct {
	Label      string `json:"label"` // main | fallback-stateless | repair
	SessionID  string `json:"session_id,omitempty"`
	Resumed    bool   `json:"resumed"`
	PromptSent string `json:"prompt_sent,omitempty"`
	Error      string `json:"error,omitempty"`
}
