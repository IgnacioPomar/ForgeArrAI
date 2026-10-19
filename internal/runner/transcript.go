package runner

import (
	"encoding/json"
	"sort"
	"strings"

	"dor/pkg/contracts"
)

// claudeTranscript extracts from Claude Code stream-json what the platform
// stores: the last result (a run can emit several when a background
// subagent finishes after the main turn), metrics, the models actually used
// and the subagents launched with their tool calls.
type claudeTranscript struct {
	sawInit      bool
	sawAssistant bool
	results      int
	last         *claudeResult
	models       map[string]bool
	mainModels   []string // models of the main thread, in order of appearance
	subagents    map[string]*contracts.SubagentUse
	order        []string
}

type claudeResult struct {
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	SessionID        string          `json:"session_id"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	TotalCostUSD     float64         `json:"total_cost_usd"`
	NumTurns         int             `json:"num_turns"`
	DurationMS       int64           `json:"duration_ms"`
	Usage            json.RawMessage `json:"usage"`
	ModelUsage       json.RawMessage `json:"modelUsage"`
	PermissionDenied json.RawMessage `json:"permission_denials"`
}

type transcriptEvent struct {
	Type            string  `json:"type"`
	Subtype         string  `json:"subtype"`
	ParentToolUseID *string `json:"parent_tool_use_id"`
	Message         struct {
		Model   string `json:"model"`
		Content []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
		} `json:"content"`
	} `json:"message"`
	ToolUseResult  json.RawMessage `json:"tool_use_result"`
	ToolUseID      string          `json:"tool_use_id"`
	Status         string          `json:"status"`
	Summary        string          `json:"summary"`
	IsBackgrounded bool            `json:"is_backgrounded"`
	Usage          json.RawMessage `json:"usage"`
}

func newClaudeTranscript() *claudeTranscript {
	return &claudeTranscript{models: map[string]bool{}, subagents: map[string]*contracts.SubagentUse{}}
}

func isSubagentTool(name string) bool { return name == "Agent" || name == "Task" }

func (t *claudeTranscript) add(line string) {
	if !strings.HasPrefix(line, "{") {
		return
	}
	var ev transcriptEvent
	if json.Unmarshal([]byte(line), &ev) != nil {
		return
	}
	parent := ""
	if ev.ParentToolUseID != nil {
		parent = *ev.ParentToolUseID
	}
	switch ev.Type {
	case "system":
		switch ev.Subtype {
		case "init":
			t.sawInit = true
		case "task_started":
			if sa := t.subagents[ev.ToolUseID]; sa != nil {
				sa.Background = sa.Background || ev.IsBackgrounded
			}
		case "task_progress":
			var u struct {
				TotalTokens int `json:"total_tokens"`
			}
			if sa := t.subagents[ev.ToolUseID]; sa != nil && json.Unmarshal(ev.Usage, &u) == nil && u.TotalTokens > 0 {
				sa.TotalTokens = u.TotalTokens
			}
		case "task_notification":
			if sa := t.subagents[ev.ToolUseID]; sa != nil {
				sa.Status = ev.Status
				sa.Summary = truncate(ev.Summary, 4000)
			}
		}
	case "assistant":
		t.sawAssistant = true
		if sa := t.subagents[parent]; sa != nil {
			if ev.Message.Model != "" && sa.Model == "" {
				sa.Model = ev.Message.Model
			}
			for _, c := range ev.Message.Content {
				if c.Type == "tool_use" {
					recordTool(sa, c.Name, c.Input)
				}
			}
		} else if ev.Message.Model != "" && parent == "" {
			t.models[ev.Message.Model] = true
			t.mainModels = appendUnique(t.mainModels, ev.Message.Model)
		}
		for _, c := range ev.Message.Content {
			if c.Type != "tool_use" || !isSubagentTool(c.Name) {
				continue
			}
			var in struct {
				SubagentType    string `json:"subagent_type"`
				Description     string `json:"description"`
				Prompt          string `json:"prompt"`
				Model           string `json:"model"`
				RunInBackground bool   `json:"run_in_background"`
			}
			_ = json.Unmarshal(c.Input, &in)
			if _, ok := t.subagents[c.ID]; !ok {
				t.order = append(t.order, c.ID)
			}
			t.subagents[c.ID] = &contracts.SubagentUse{
				ToolUseID: c.ID, SubagentType: in.SubagentType, Description: in.Description,
				Prompt: truncate(in.Prompt, 4000), Model: in.Model, Background: in.RunInBackground,
			}
		}
	case "user":
		var res struct {
			ResolvedModel     string `json:"resolvedModel"`
			Status            string `json:"status"`
			IsAsync           bool   `json:"isAsync"`
			TotalTokens       int    `json:"totalTokens"`
			TotalToolUseCount int    `json:"totalToolUseCount"`
		}
		if !strings.HasPrefix(strings.TrimSpace(string(ev.ToolUseResult)), "{") || json.Unmarshal(ev.ToolUseResult, &res) != nil {
			return
		}
		for _, c := range ev.Message.Content {
			sa := t.subagents[c.ToolUseID]
			if c.Type != "tool_result" || sa == nil {
				continue
			}
			if res.ResolvedModel != "" {
				sa.Model = res.ResolvedModel
			}
			sa.Background = sa.Background || res.IsAsync
			if res.Status != "" && sa.Status == "" {
				sa.Status = res.Status
			}
			if res.TotalTokens > sa.TotalTokens {
				sa.TotalTokens = res.TotalTokens
			}
		}
	case "result":
		var r claudeResult
		if json.Unmarshal([]byte(line), &r) == nil {
			t.results++
			t.last = &r
			var mu map[string]json.RawMessage
			if json.Unmarshal(r.ModelUsage, &mu) == nil {
				for m := range mu {
					t.models[m] = true
				}
			}
		}
	}
}

// recordTool counts a tool call of a subagent and keeps what it read.
func recordTool(sa *contracts.SubagentUse, name string, input json.RawMessage) {
	sa.ToolCalls++
	if sa.Tools == nil {
		sa.Tools = map[string]int{}
	}
	sa.Tools[name]++
	var in struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
		Command  string `json:"command"`
	}
	_ = json.Unmarshal(input, &in)
	switch name {
	case "Read":
		if in.FilePath != "" && len(sa.FilesRead) < 500 {
			sa.FilesRead = appendUnique(sa.FilesRead, in.FilePath)
		}
	case "Bash":
		if in.Command != "" && len(sa.Commands) < 200 {
			sa.Commands = append(sa.Commands, truncate(in.Command, 300))
		}
	case "Grep", "Glob":
		if in.Pattern != "" && len(sa.Commands) < 200 {
			sa.Commands = append(sa.Commands, truncate(name+" "+in.Pattern+" "+in.Path, 300))
		}
	}
}

func (t *claudeTranscript) subagentList() []contracts.SubagentUse {
	out := make([]contracts.SubagentUse, 0, len(t.order))
	for _, id := range t.order {
		out = append(out, *t.subagents[id])
	}
	return out
}

func (t *claudeTranscript) modelList() []string {
	out := make([]string, 0, len(t.models))
	for m := range t.models {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// codexTranscript extracts the thread id, token usage and errors from
// `codex exec --json`.
type codexTranscript struct {
	threadID string
	turns    int
	usage    map[string]int64
	errors   []string
	messages int
}

func newCodexTranscript() *codexTranscript { return &codexTranscript{usage: map[string]int64{}} }

func (t *codexTranscript) add(line string) {
	var ev struct {
		Type     string           `json:"type"`
		ThreadID string           `json:"thread_id"`
		Usage    map[string]int64 `json:"usage"`
		Message  string           `json:"message"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
		Item struct {
			Type string `json:"type"`
		} `json:"item"`
	}
	if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil {
		return
	}
	switch ev.Type {
	case "thread.started":
		t.threadID = ev.ThreadID
	case "turn.completed":
		t.turns++
		for k, v := range ev.Usage {
			t.usage[k] += v
		}
	case "turn.failed", "error":
		msg := ev.Message
		if ev.Error != nil {
			msg = ev.Error.Message
		}
		t.errors = append(t.errors, msg)
	case "item.completed":
		if ev.Item.Type == "agent_message" {
			t.messages++
		}
	}
}

// modelListMainFirst is modelList with the models of the main thread first:
// the model that answered, not one a subagent happened to use.
func (t *claudeTranscript) modelListMainFirst() []string {
	out := append([]string{}, t.mainModels...)
	for _, m := range t.modelList() {
		out = appendUnique(out, m)
	}
	return out
}
