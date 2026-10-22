package workflowdef

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dor/pkg/contracts"
)

// Evaluators of a tool run; they are the ones the runner implements.
const (
	evaluatorGoTestJSON = "go-test-json"
	evaluatorExitCode   = "exit-code"
)

var toolEvaluators = []string{evaluatorExitCode, evaluatorGoTestJSON}

// Argv is the command split into arguments.
func (t ToolDef) Argv() ([]string, error) { return SplitCommand(t.Command) }

// EvaluatorOrDefault is the evaluator, exit-code when none is set.
func (t ToolDef) EvaluatorOrDefault() string {
	if t.Evaluator == "" {
		return evaluatorExitCode
	}
	return t.Evaluator
}

// SplitCommand splits a command line into arguments: whitespace separates,
// single quotes keep everything literal, double quotes allow \" and \\, and
// a backslash escapes the next character elsewhere. There is no expansion:
// the result is run directly, not through a shell.
func SplitCommand(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == ' ' || r == '\t' || r == '\n':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		case r == '\'':
			inArg = true
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				cur.WriteRune(rs[j])
				j++
			}
			if j == len(rs) {
				return nil, fmt.Errorf("unterminated single quote")
			}
			i = j
		case r == '"':
			inArg = true
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				if rs[j] == '\\' && j+1 < len(rs) && (rs[j+1] == '"' || rs[j+1] == '\\') {
					j++
				}
				cur.WriteRune(rs[j])
				j++
			}
			if j == len(rs) {
				return nil, fmt.Errorf("unterminated double quote")
			}
			i = j
		case r == '\\':
			if i+1 == len(rs) {
				return nil, fmt.Errorf("trailing backslash")
			}
			inArg = true
			i++
			cur.WriteRune(rs[i])
		default:
			inArg = true
			cur.WriteRune(r)
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	return args, nil
}

var promptRefRE = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]{0,63})@([1-9][0-9]*)$`)

// ParseSkillRef splits "key@version". The version is mandatory so a flow
// always runs the same prompt text.
func ParseSkillRef(ref string) (key string, version int, err error) {
	m := promptRefRE.FindStringSubmatch(ref)
	if m == nil {
		return "", 0, fmt.Errorf("prompt %q must be key@version, e.g. implementer@3", ref)
	}
	version, err = strconv.Atoi(m[2])
	if err != nil {
		return "", 0, fmt.Errorf("prompt %q: version out of range", ref)
	}
	return m[1], version, nil
}

// ModelTask means "the model approved for the unit in the plan".
const ModelTask = "task"

// The names of "the model of the task" and "the session of the task" in the
// definitions of schema 4 and before. Parse rewrites them; a definition
// built in code with them is read the same.
const (
	modelTaskLegacy   = "unit"
	sessionTaskLegacy = "unit"
)

func isTaskModel(m string) bool { return m == ModelTask || m == modelTaskLegacy }

var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,63}$`)

// ModelFor resolves the model of an agent step. taskModel is the model of
// the unit in the plan and complexity its complexity. An empty result means
// "the default of the CLI".
func (s Step) ModelFor(unitModel, complexity string) string {
	if m, ok := s.FixedModel(complexity); ok {
		return m
	}
	return unitModel
}

// FixedModel is the model the step fixes for a unit of this complexity
// (model, or model_by_complexity for it); ok is false when the step takes
// the model of the unit (no model, or model: unit). A fixed model is
// configuration published by people: it overrides the model the selection
// policy assigned to the unit, and the snapshot of the unit records it.
func (s Step) FixedModel(complexity string) (string, bool) {
	choice := s.Model
	if m, ok := s.ModelByComplexity[complexity]; ok {
		choice = m
	}
	if choice == "" || isTaskModel(choice) {
		return "", false
	}
	return choice, true
}

// TaskModelOverrides are the agent steps of the unit stage that fix their
// own model for a unit of this complexity, in declaration order: in them
// the model of the unit selection does not apply.
func (d Definition) TaskModelOverrides(complexity string) []contracts.StepModelOverride {
	var out []contracts.StepModelOverride
	for _, s := range d.Task {
		if s.Kind != KindAgent {
			continue
		}
		if m, ok := s.FixedModel(complexity); ok {
			out = append(out, contracts.StepModelOverride{Step: s.ID, Model: m})
		}
	}
	return out
}

// SessionOrDefault is the session policy, new when none is set.
func (s Step) SessionOrDefault() string {
	if s.Session == "" {
		return SessionNew
	}
	if s.Session == sessionTaskLegacy {
		return SessionTask
	}
	return s.Session
}

// SeveritiesOrDefault are the severities on_findings reacts to.
func (o OnFindings) SeveritiesOrDefault() []string {
	if len(o.Severity) == 0 {
		return slices.Clone(DefaultFindingSeverities)
	}
	return o.Severity
}
