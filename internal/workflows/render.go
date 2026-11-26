package workflows

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// Variables are the placeholders ({{name}}) a prompt template may use. The
// circuit fills the ones that apply to the step; the others render empty.
var Variables = []contracts.PromptVariable{
	{Name: "branch", Description: "branch of the task"},
	{Name: "spec", Description: "full specification (plan) of the story"},
	{Name: "task.index", Description: "position of the task, from 1"},
	{Name: "task.total", Description: "number of tasks of the plan"},
	{Name: "task.title", Description: "title of the task"},
	{Name: "task.spec", Description: "specification of the task"},
	{Name: "previous_tasks", Description: "summary of the tasks already delivered"},
	{Name: "context_repos", Description: "other repositories of the notebook, as context"},
	{Name: "handoff_path", Description: "absolute path where the agent writes the handoff"},
	{Name: "test_command", Description: "command the platform runs on the delivered commit"},
	{Name: "tested_commit", Description: "commit the tests ran on"},
	{Name: "round", Description: "number of the correction round"},
	{Name: "max_corrections", Description: "limit of correction rounds"},
	{Name: "diagnostics", Description: "extract of the failing output, produced by code"},
	{Name: "previous_handoff", Description: "handoff of the previous delivery of the unit"},
	{Name: "findings", Description: "findings of an adversary that must be fixed"},
	{Name: "answers", Description: "answers of the human to the questions of the agent"},
	{Name: "decision", Description: "decision of the human on a redesign request"},
	// The conflict resolver (conflict-resolver@N).
	{Name: "target", Description: "target branch the idea is integrated into"},
	{Name: "target_tip", Description: "tip of the target the merge starts from (ours)"},
	{Name: "story_tip", Description: "tip of the story being merged (theirs)"},
	{Name: "merge_base", Description: "merge base of the idea and the target"},
	{Name: "strategy", Description: "integration strategy (merge_no_ff)"},
	{Name: "conflicts", Description: "the conflicted paths, with their kind"},
	{Name: "merge_context", Description: "git status and base, ours and theirs of each conflict, filled by the runner"},
	{Name: "attempt", Description: "number of the attempt of the resolver"},
	{Name: "max_attempts", Description: "limit of attempts of the resolver"},
	{Name: "human_decisions", Description: "what people decided about the conflicts"},
}

// The names the variables had before the agile vocabulary are listed after the
// current ones, as aliases: published skills keep using them and they render
// the same value.
func init() {
	for _, v := range slices.Clone(Variables) {
		if old, ok := workflowdef.VariableAliases[v.Name]; ok {
			Variables = append(Variables, contracts.PromptVariable{Name: old, Description: v.Description, AliasOf: v.Name})
		}
	}
}

// TemplateVariables lists the distinct placeholders of a template, sorted.
func TemplateVariables(text string) []string { return workflowdef.TemplateVariables(text) }

// UnknownVariables returns the placeholders of text that are not in Variables.
func UnknownVariables(text string) []string {
	var unknown []string
	for _, n := range TemplateVariables(text) {
		if !slices.ContainsFunc(Variables, func(v contracts.PromptVariable) bool { return v.Name == n }) {
			unknown = append(unknown, n)
		}
	}
	return unknown
}

// Render replaces every {{name}} with its value in one pass (see
// workflowdef.RenderTemplate, which the circuit uses to render the prompts of a
// task). Placeholders without a value render empty and are returned in
// missing (sorted, distinct).
func Render(text string, vars map[string]string) (rendered string, missing []string) {
	return workflowdef.RenderTemplate(text, vars)
}

// Hash is the address of a text in prompt_blobs.
func Hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func trimmed(s string) string { return strings.TrimSpace(s) }
