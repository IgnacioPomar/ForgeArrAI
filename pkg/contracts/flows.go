package contracts

import (
	"encoding/json"
	"time"
)

// Where a resolved flow comes from.
const (
	FlowSourceStory  = "idea"
	FlowSourceSpace  = "space"
	FlowSourceGlobal = "global"
)

// Statuses of a flow or prompt version.
const (
	VersionDraft     = "draft"
	VersionPublished = "published"
)

// FlowView is the head of a flow with a summary of its versions.
type FlowView struct {
	ID            string  `json:"id"`
	SpaceID       *string `json:"space_id"`
	Name          string  `json:"name"`
	GlobalDefault bool    `json:"global_default"`
	// PublishedVersion is the latest published version, 0 if none.
	PublishedVersion int  `json:"published_version"`
	HasDraft         bool `json:"has_draft"`
	// Policy is the delivery profile of the published version.
	Policy    string    `json:"policy,omitempty"`
	HasTests  bool      `json:"has_tests"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// FlowVersionView is one version. Definition is definition_json; Layout is
// the editor's node positions, kept apart and never read by the circuit.
type FlowVersionView struct {
	FlowID      string          `json:"flow_id"`
	Version     int             `json:"version"`
	Status      string          `json:"status"`
	Definition  json.RawMessage `json:"definition"`
	Layout      json.RawMessage `json:"layout,omitempty"`
	Policy      string          `json:"policy,omitempty"`
	HasTests    bool            `json:"has_tests"`
	CreatedAt   time.Time       `json:"created_at"`
	PublishedAt *time.Time      `json:"published_at,omitempty"`
}

type FlowDetail struct {
	FlowView
	Versions []FlowVersionView `json:"versions"`
}

type CreateFlowRequest struct {
	Name string `json:"name"`
	// SpaceID scopes the flow to a notebook; empty makes it global.
	SpaceID    *string         `json:"space_id,omitempty"`
	Definition json.RawMessage `json:"definition"`
	Layout     json.RawMessage `json:"layout,omitempty"`
}

type UpdateFlowRequest struct {
	Name string `json:"name"`
}

// SaveFlowDraftRequest replaces the draft. The definition only has to be a
// JSON object here; publishing validates it.
type SaveFlowDraftRequest struct {
	Definition json.RawMessage `json:"definition"`
	Layout     json.RawMessage `json:"layout,omitempty"`
}

type ValidateFlowRequest struct {
	Definition json.RawMessage `json:"definition"`
}

// FlowIssue locates a validation problem in a step (StepID), in an entry of
// "tools" (Tool) or in the definition itself (both empty).
type FlowIssue struct {
	StepID string `json:"step_id,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Check  string `json:"check,omitempty"`
	Gate   string `json:"gate,omitempty"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

type ValidateFlowResponse struct {
	Valid    bool        `json:"valid"`
	Policy   string      `json:"policy,omitempty"`
	HasTests bool        `json:"has_tests"`
	Issues   []FlowIssue `json:"issues"`
}

// FlowValidationError is the body of a 422 when publishing or saving a flow
// that does not validate.
type FlowValidationError struct {
	Code      string      `json:"code"`
	Message   string      `json:"message,omitempty"`
	RequestID string      `json:"request_id"`
	Issues    []FlowIssue `json:"issues"`
}

// SetFlowRequest chooses the flow of a notebook or an idea; nil clears it.
type SetFlowRequest struct {
	FlowID *string `json:"flow_id"`
}

// ResolvedFlow is the flow an idea runs: its own choice, the closest
// notebook's, or the global default. Version is pinned at the latest
// published one when the task is created.
type ResolvedFlow struct {
	FlowID  string `json:"flow_id"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	Source  string `json:"source"`
	// SourceSpaceID is the notebook that supplied the flow, for source space.
	SourceSpaceID string `json:"source_space_id,omitempty"`
	Policy        string `json:"policy,omitempty"`
	HasTests      bool   `json:"has_tests"`
	// Runnable is false when new tasks cannot pin this version (a v2 flow);
	// NotRunnableReason says what to do.
	Runnable          bool   `json:"runnable"`
	NotRunnableReason string `json:"not_runnable_reason,omitempty"`
}

// PromptTemplateView is a prompt with a summary of its versions.
type PromptTemplateView struct {
	Key              string    `json:"key"`
	Name             string    `json:"name"`
	Role             string    `json:"role"`
	PublishedVersion int       `json:"published_version"`
	HasDraft         bool      `json:"has_draft"`
	CreatedAt        time.Time `json:"created_at"`
}

type PromptVersionView struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
	Status  string `json:"status"`
	// Sha256 is the hash of Content; runs record it.
	Sha256       string     `json:"sha256"`
	Content      string     `json:"content"`
	OutputSchema string     `json:"output_schema,omitempty"`
	Variables    []string   `json:"variables"`
	CreatedAt    time.Time  `json:"created_at"`
	PublishedAt  *time.Time `json:"published_at,omitempty"`
}

type PromptDetail struct {
	PromptTemplateView
	Versions []PromptVersionView `json:"versions"`
}

type CreatePromptRequest struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	Content      string `json:"content"`
	OutputSchema string `json:"output_schema,omitempty"`
}

type SavePromptDraftRequest struct {
	Content      string `json:"content"`
	OutputSchema string `json:"output_schema,omitempty"`
}

type RenderPromptRequest struct {
	Variables map[string]string `json:"variables"`
}

type RenderPromptResponse struct {
	Text   string `json:"text"`
	Sha256 string `json:"sha256"`
	// Missing lists the variables of the template that had no value.
	Missing []string `json:"missing"`
}

// PromptVariable documents one variable templates may use.
type PromptVariable struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// AliasOf is the variable this one is the old name of; both render the
	// same value. Empty for the current names.
	AliasOf string `json:"alias_of,omitempty"`
}
