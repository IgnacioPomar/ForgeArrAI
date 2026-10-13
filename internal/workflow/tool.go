package workflow

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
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

// ParsePromptRef splits "key@version". The version is mandatory so a flow
// always runs the same prompt text.
func ParsePromptRef(ref string) (key string, version int, err error) {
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

// ModelUnit means "the model approved for the unit in the plan".
const ModelUnit = "unit"

var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,63}$`)

// ModelFor resolves the model of an agent step. unitModel is the model of
// the unit in the plan and complexity its complexity. An empty result means
// "the default of the CLI".
func (s Step) ModelFor(unitModel, complexity string) string {
	choice := s.Model
	if len(s.ModelByComplexity) > 0 {
		if m, ok := s.ModelByComplexity[complexity]; ok {
			choice = m
		}
	}
	if choice == "" || choice == ModelUnit {
		return unitModel
	}
	return choice
}

// SessionOrDefault is the session policy, new when none is set.
func (s Step) SessionOrDefault() string {
	if s.Session == "" {
		return SessionNew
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
