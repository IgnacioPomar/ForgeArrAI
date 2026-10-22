package workflowdef

import (
	"regexp"
	"sort"
)

var placeholderRE = regexp.MustCompile(`\{\{\s*([a-z][a-z0-9_.]*)\s*\}\}`)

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
