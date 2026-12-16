package contracts

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Tools (families) a story can be elaborated with.
const (
	ChatToolClaude = "claude"
	ChatToolCodex  = "codex"
)

// ChatTools lists them in the order the UI offers them.
var ChatTools = []string{ChatToolClaude, ChatToolCodex}

// Roles and statuses of the messages of a conversation.
const (
	ChatRoleUser      = "user"
	ChatRoleAssistant = "assistant"
	ChatRoleSystem    = "system"

	ChatPending   = "pending"
	ChatRunning   = "running"
	ChatDone      = "done"
	ChatFailed    = "failed"
	ChatCancelled = "cancelled"
)

// Sources of a draft, and of the prompt of a conversation.
const (
	DraftSourceAI   = "ai"
	DraftSourceUser = "user"

	// ElaborationPromptOverride: a text that replaces the pinned prompt for
	// one story. Pinned: the version the conversation fixed when it started.
	// Space and Global are where the notebook chain resolves the key.
	ElaborationPromptOverride = "override"
	ElaborationPromptPinned   = "pinned"
	ElaborationPromptSpace    = "space"
	ElaborationPromptGlobal   = "global"
)

// Statuses of the verification of the claims of a story against the code.
const (
	VerificationVerified    = "verified"
	VerificationPartial     = "partial"
	VerificationNotPossible = "not_possible"
)

// Kinds of reference an answer cites.
var ReferenceKinds = []string{"code", "doc", "other"}

// OutcomeElaborated is the outcome of an elaboration turn.
const OutcomeElaborated = "elaborated"

// ElaborationPromptKey is the global template of the elaboration prompt.
const ElaborationPromptKey = "idea-elaboration"

// ElaborateSpec is one turn of an elaboration conversation, run headless and
// read-only. The server renders both prompts: Prompt is what a resumed
// session gets (SessionID, Resume) and StatelessPrompt is the whole context
// for a new session (Codex, a changed model, a failed resume).
type ElaborateSpec struct {
	RunID           string          `json:"run_id"`
	Tool            string          `json:"tool"` // claude | codex
	Model           string          `json:"model,omitempty"`
	Mode            string          `json:"mode"`
	SessionID       string          `json:"session_id"`
	Resume          bool            `json:"resume"`
	Prompt          string          `json:"prompt"`
	StatelessPrompt string          `json:"stateless_prompt"`
	SystemPrompt    string          `json:"system_prompt"`
	SystemPromptRef PromptRef       `json:"system_prompt_ref"`
	OutputSchema    json.RawMessage `json:"output_schema"`
	OutputSchemaRef PromptRef       `json:"output_schema_ref"`
	PermissionMode  string          `json:"permission_mode,omitempty"`
	DisallowedTools []string        `json:"disallowed_tools,omitempty"`
	MaxBudgetUSD    float64         `json:"max_budget_usd,omitempty"`
	TimeoutSeconds  int             `json:"timeout_seconds,omitempty"`
}

// Reference is something the assistant relied on, in the repository.
type Reference struct {
	Kind  string `json:"kind"` // code | doc | other
	Path  string `json:"path"`
	Lines string `json:"lines"`
	Note  string `json:"note"`
}

// Verification says whether the claims were checked against the code.
type Verification struct {
	Status string `json:"status"` // verified | partial | not_possible
	Note   string `json:"note"`
}

// Classification splits what the assistant found.
type Classification struct {
	Confirmed     []string `json:"confirmed"`
	Suggestions   []string `json:"suggestions"`
	OpenQuestions []string `json:"open_questions"`
}

// ElaborationOutput is the structured output of a turn, as defined by the
// output schema. DraftMD is the whole story as it would read once applied,
// or nil.
type ElaborationOutput struct {
	ReplyMD        string         `json:"reply_md"`
	References     []Reference    `json:"references"`
	Verification   Verification   `json:"verification"`
	Classification Classification `json:"classification"`
	DraftMD        *string        `json:"draft_md"`
}

// Validate checks what the JSON schema cannot guarantee on every provider.
func (o ElaborationOutput) Validate() error {
	if strings.TrimSpace(o.ReplyMD) == "" {
		return invalid("empty reply_md")
	}
	for i, r := range o.References {
		if !slices.Contains(ReferenceKinds, r.Kind) {
			return invalid("reference %d: kind %q", i, r.Kind)
		}
	}
	switch o.Verification.Status {
	case VerificationVerified, VerificationPartial, VerificationNotPossible:
	default:
		return invalid("verification status %q", o.Verification.Status)
	}
	return nil
}

// Normalize makes the output safe to store: lists are never null and a blank
// draft counts as none.
func (o ElaborationOutput) Normalize() ElaborationOutput {
	if o.References == nil {
		o.References = []Reference{}
	}
	if o.Classification.Confirmed == nil {
		o.Classification.Confirmed = []string{}
	}
	if o.Classification.Suggestions == nil {
		o.Classification.Suggestions = []string{}
	}
	if o.Classification.OpenQuestions == nil {
		o.Classification.OpenQuestions = []string{}
	}
	if o.DraftMD != nil && strings.TrimSpace(*o.DraftMD) == "" {
		o.DraftMD = nil
	}
	return o
}

// ElaborateOutput is the result published for an elaborate action. SessionID
// is empty for tools whose turns are always stateless.
type ElaborateOutput struct {
	Outcome    string            `json:"outcome"` // elaborated
	Result     ElaborationOutput `json:"result"`
	SessionID  string            `json:"session_id"`
	ModeUsed   string            `json:"mode_used"`
	Fallback   string            `json:"fallback,omitempty"` // why a resume became stateless
	Repaired   bool              `json:"repaired,omitempty"` // a repair turn produced the output
	Invocation *Invocation       `json:"invocation,omitempty"`
	Model      string            `json:"model,omitempty"`
	BaseCommit string            `json:"base_commit,omitempty"`
	Metrics    RunMetrics        `json:"metrics"`
	LogsRef    string            `json:"logs_ref,omitempty"`
}

// ElaborationPromptRef is an elaboration prompt resolved from the notebook
// chain: the key, its latest published version and where the key came from.
type ElaborationPromptRef struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
	Sha256  string `json:"sha256"`
	Source  string `json:"source"` // space | global
	// SourceSpaceID is the notebook that supplied the key, for source space.
	SourceSpaceID string `json:"source_space_id,omitempty"`
}

// SpaceElaborationPromptView is the elaboration prompt of a notebook: its own
// choice (Key, nil to inherit) and the one its stories use.
type SpaceElaborationPromptView struct {
	Key       *string              `json:"key"`
	Effective ElaborationPromptRef `json:"effective"`
}

// SetSpaceElaborationPromptRequest chooses the prompt template of a
// notebook; a nil Key inherits.
type SetSpaceElaborationPromptRequest struct {
	Key *string `json:"key"`
}

// ChatPromptView is the prompt of a conversation: the version it pinned, the
// text that applies (the override of the story when there is one) and where
// it comes from.
type ChatPromptView struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
	Sha256  string `json:"sha256"`
	// Source is override, or where the notebook chain resolves the key now
	// (space, global), or pinned when the notebook chooses another key.
	Source        string `json:"source"`
	SourceSpaceID string `json:"source_space_id,omitempty"`
	// Content is the effective text; PinnedContent is the pinned version's,
	// only when an override hides it.
	Content       string `json:"content"`
	PinnedContent string `json:"pinned_content,omitempty"`
	Overridden    bool   `json:"overridden"`
	// LatestVersion is the latest published version of the key; the
	// conversation can be moved to it explicitly.
	LatestVersion int `json:"latest_version"`
}

// ChatMessageView is one message of the conversation. Output holds the
// structure of a finished assistant message.
type ChatMessageView struct {
	ID             string             `json:"id"`
	Seq            int                `json:"seq"`
	Role           string             `json:"role"`
	ContentMD      string             `json:"content_md"`
	Status         string             `json:"status"`
	RunID          string             `json:"run_id,omitempty"`
	Tool           string             `json:"tool,omitempty"`
	ModelRequested string             `json:"model_requested,omitempty"`
	ModelUsed      string             `json:"model_used,omitempty"`
	Output         *ElaborationOutput `json:"output,omitempty"`
	Error          string             `json:"error,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
}

// ChatDraftView is a proposal of the story text. AppliedVersion is the
// version of the story that came out of applying it.
type ChatDraftView struct {
	ID             string    `json:"id"`
	MessageID      string    `json:"message_id,omitempty"`
	ContentMD      string    `json:"content_md"`
	Source         string    `json:"source"` // ai | user
	AppliedVersion *int      `json:"applied_version,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// StoryChatView is the elaboration conversation of a story. ReadOnly is true
// once the story is closed; HasCode tells whether the assistant can read a
// repository (without one it can only answer "not_possible" checks).
type StoryChatView struct {
	ID           string            `json:"id"`
	StoryID      string            `json:"idea_id"`
	Tool         string            `json:"tool"`
	Model        string            `json:"model"`
	Prompt       ChatPromptView    `json:"prompt"`
	Messages     []ChatMessageView `json:"messages"`
	Drafts       []ChatDraftView   `json:"drafts"`
	Draft        *ChatDraftView    `json:"draft,omitempty"` // the latest
	StoryVersion int               `json:"story_version"`
	Busy         bool              `json:"busy"` // a turn is in flight
	ReadOnly     bool              `json:"read_only"`
	HasCode      bool              `json:"has_code"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// StartChatRequest opens the conversation of a story. Tool and Model default
// to the configured ones; PromptOverride, if any, replaces the prompt for
// this story only.
type StartChatRequest struct {
	Tool           string `json:"tool,omitempty"`
	Model          string `json:"model,omitempty"`
	PromptOverride string `json:"prompt_override,omitempty"`
	// SkillKey picks an elaborator skill for this story instead of the
	// notebook's; empty keeps the notebook's.
	SkillKey string `json:"skill_key,omitempty"`
}

// PostChatMessageRequest sends a message and starts a turn. A Tool or Model
// other than the conversation's switches it: the context travels in the
// stateless prompt.
type PostChatMessageRequest struct {
	ContentMD string `json:"content_md"`
	Tool      string `json:"tool,omitempty"`
	Model     string `json:"model,omitempty"`
}

// RetryChatMessageRequest retries a failed or cancelled turn, optionally
// with another tool or model.
type RetryChatMessageRequest struct {
	Tool  string `json:"tool,omitempty"`
	Model string `json:"model,omitempty"`
}

// SaveDraftRequest stores the text the user edited as the current draft.
type SaveDraftRequest struct {
	ContentMD string `json:"content_md"`
}

// ApplyDraftRequest applies a draft as a new version of the story.
// ExpectedVersion, when set, must be the current version of the story: it
// protects a version added meanwhile from being overwritten unseen.
type ApplyDraftRequest struct {
	ExpectedVersion int `json:"expected_version,omitempty"`
}

// SetChatPromptRequest changes the prompt of a conversation; exactly one
// field is set. UpdateToVersion moves the pinned key to another published
// version; OverrideMD replaces the text for this story; ClearOverride goes
// back to the pinned version.
type SetChatPromptRequest struct {
	UpdateToVersion int     `json:"update_to_version,omitempty"`
	OverrideMD      *string `json:"override_md,omitempty"`
	ClearOverride   bool    `json:"clear_override,omitempty"`
	// SkillKey switches the conversation to another elaborator skill at its
	// latest published version and removes the own prompt of the story.
	SkillKey string `json:"skill_key,omitempty"`
}
