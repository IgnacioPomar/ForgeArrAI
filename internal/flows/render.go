package flows

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"sort"
	"strings"

	"dor/pkg/contracts"
)

// Variables are the placeholders ({{name}}) a prompt template may use. The
// circuit fills the ones that apply to the step; the others render empty.
var Variables = []contracts.PromptVariable{
	{Name: "branch", Description: "branch of the task"},
	{Name: "spec", Description: "full specification (plan) of the idea"},
	{Name: "unit.index", Description: "position of the unit, from 1"},
	{Name: "unit.total", Description: "number of units of the plan"},
	{Name: "unit.title", Description: "title of the unit"},
	{Name: "unit.spec", Description: "specification of the unit"},
	{Name: "previous_units", Description: "summary of the units already delivered"},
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
}

var placeholderRE = regexp.MustCompile(`\{\{\s*([a-z][a-z0-9_.]*)\s*\}\}`)

// TemplateVariables lists the distinct placeholders of a template, sorted.
func TemplateVariables(text string) []string {
	seen := map[string]bool{}
	var names []string
	for _, m := range placeholderRE.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	sort.Strings(names)
	return names
}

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

// Render replaces every {{name}} with its value in one pass: values are
// never scanned again, so the result depends only on the template and the
// values. Placeholders without a value render empty and are returned in
// missing (sorted, distinct).
func Render(text string, vars map[string]string) (rendered string, missing []string) {
	seen := map[string]bool{}
	rendered = placeholderRE.ReplaceAllStringFunc(text, func(m string) string {
		name := placeholderRE.FindStringSubmatch(m)[1]
		v, ok := vars[name]
		if !ok && !seen[name] {
			seen[name] = true
			missing = append(missing, name)
		}
		return v
	})
	sort.Strings(missing)
	return rendered, missing
}

// Hash is the address of a text in prompt_blobs.
func Hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func trimmed(s string) string { return strings.TrimSpace(s) }
