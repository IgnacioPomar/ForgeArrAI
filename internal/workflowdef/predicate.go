package workflowdef

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// Predicate is a named, server-evaluated condition allowed in "when".
// Besides the plain names below, four take an argument after a colon:
// risk:<level>, unit_risk:<R0..R3>, complexity:<level> and changed_files_match:<glob>.
type Predicate string

const (
	PredBlockingQuestionsOpen Predicate = "blocking_questions_open"
	PredQuestionsAnswered     Predicate = "questions_answered"
	PredDependenciesDone      Predicate = "dependencies_done"
	PredRequiredTestsGreen    Predicate = "required_tests_green"
	PredRequiredTestsFailed   Predicate = "required_tests_failed"
	// PredPreviousFailed holds when a step it follows ended failed.
	PredPreviousFailed Predicate = "previous_failed"
)

// Parametrized predicate names.
const (
	predRisk              = "risk"
	predUnitRisk          = "unit_risk"
	predComplexity        = "complexity"
	predChangedFilesMatch = "changed_files_match"
)

// Levels of "risk:" and "complexity:". Complexity are those of the plan units.
var (
	RiskLevels       = []string{"low", "medium", "high"}
	ComplexityLevels = []string{"low", "medium", "high"}
)

// UnitRiskLevels of "unit_risk:": the R0-R3 evaluation of a plan unit. It
// only adds safeguards; it never selects a model.
var UnitRiskLevels = []string{"R0", "R1", "R2", "R3"}

var plainPredicates = []Predicate{
	PredBlockingQuestionsOpen, PredQuestionsAnswered, PredDependenciesDone,
	PredRequiredTestsGreen, PredRequiredTestsFailed, PredPreviousFailed,
}

// ParsePredicate splits a predicate into name and argument and checks that
// it belongs to the closed set. Anything else is an error: "when" never
// carries code.
func ParsePredicate(p Predicate) (name, arg string, err error) {
	if slices.Contains(plainPredicates, p) {
		return string(p), "", nil
	}
	name, arg, found := strings.Cut(string(p), ":")
	if !found {
		return "", "", fmt.Errorf("unknown predicate %q", p)
	}
	switch name {
	case predRisk:
		if !slices.Contains(RiskLevels, arg) {
			return "", "", fmt.Errorf("risk level %q is not one of %v", arg, RiskLevels)
		}
	case predUnitRisk:
		if !slices.Contains(UnitRiskLevels, arg) {
			return "", "", fmt.Errorf("unit risk %q is not one of %v", arg, UnitRiskLevels)
		}
	case predComplexity:
		if !slices.Contains(ComplexityLevels, arg) {
			return "", "", fmt.Errorf("complexity %q is not one of %v", arg, ComplexityLevels)
		}
	case predChangedFilesMatch:
		if arg == "" {
			return "", "", fmt.Errorf("changed_files_match needs a glob")
		}
		if _, err := path.Match(arg, ""); err != nil {
			return "", "", fmt.Errorf("changed_files_match glob %q: %w", arg, err)
		}
	default:
		return "", "", fmt.Errorf("unknown predicate %q", p)
	}
	return name, arg, nil
}

// matchChangedFile applies a changed_files_match glob. A pattern without a
// slash matches the base name, so "*.go" covers files at any depth.
func matchChangedFile(glob, file string) bool {
	target := file
	if !strings.Contains(glob, "/") {
		target = path.Base(file)
	}
	ok, err := path.Match(glob, target)
	return err == nil && ok
}
