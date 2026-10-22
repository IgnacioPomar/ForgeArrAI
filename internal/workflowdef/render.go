package workflowdef

import (
	"regexp"
	"sort"
)

var placeholderRE = regexp.MustCompile(`\{\{\s*([a-z][a-z0-9_.]*)\s*\}\}`)

// VariableAliases maps each template variable of the agile vocabulary to the
// name it had. A published skill keeps the placeholders it was written with,
// so both render the same value: RenderTemplate looks a placeholder up by its
// own name and then by the other one.
var VariableAliases = map[string]string{
	"task.index":     "unit.index",
	"task.total":     "unit.total",
	"task.title":     "unit.title",
	"task.spec":      "unit.spec",
	"previous_tasks": "previous_units",
	"story_tip":      "idea_tip",
}

var legacyVariableAliases = func() map[string]string {
	out := make(map[string]string, len(VariableAliases))
	for cur, old := range VariableAliases {
		out[old] = cur
	}
	return out
}()

// lookupVariable returns the value of a placeholder, by its name or by the
// name it is an alias of.
func lookupVariable(vars map[string]string, name string) (string, bool) {
	if v, ok := vars[name]; ok {
		return v, true
	}
	if other, ok := VariableAliases[name]; ok {
		v, ok := vars[other]
		return v, ok
	}
	if other, ok := legacyVariableAliases[name]; ok {
		v, ok := vars[other]
		return v, ok
	}
	return "", false
}

// TemplateVariables lists the distinct placeholders ({{name}}) of a prompt
// template, sorted.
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

// RenderTemplate replaces every {{name}} with its value in one pass: values
// are never scanned again, so the result depends only on the template and
// the values. Placeholders without a value render empty and are returned in
// missing (sorted, distinct).
func RenderTemplate(text string, vars map[string]string) (rendered string, missing []string) {
	seen := map[string]bool{}
	rendered = placeholderRE.ReplaceAllStringFunc(text, func(m string) string {
		name := placeholderRE.FindStringSubmatch(m)[1]
		v, ok := lookupVariable(vars, name)
		if !ok && !seen[name] {
			seen[name] = true
			missing = append(missing, name)
		}
		return v
	})
	sort.Strings(missing)
	return rendered, missing
}
