package runner

import (
	"encoding/json"
	"fmt"
	"strings"

	"dor/pkg/contracts"
)

const maxDiagnostic = 32 << 10

// goTestEvent is one line of `go test -json`.
type goTestEvent struct {
	Action     string `json:"Action"`
	Package    string `json:"Package"`
	Test       string `json:"Test"`
	Output     string `json:"Output"`
	ImportPath string `json:"ImportPath"`
}

// evaluation is the normalized classification of a finished command.
type evaluation struct {
	outcome        string
	classification string
	diagnostic     string
}

// evaluateExitCode trusts only the exit code: a non-zero code is a test
// failure whose cause is not known.
func evaluateExitCode(exitCode int, stdout, stderr string) evaluation {
	if exitCode == 0 {
		return evaluation{outcome: contracts.OutcomeTestsPassed}
	}
	return evaluation{
		outcome:        contracts.OutcomeTestsFailed,
		classification: "ambiguous",
		diagnostic:     tail(stdout+"\n"+stderr, maxDiagnostic),
	}
}

// evaluateGoTestJSON classifies `go test -json` output. Failing tests are
// test failures; failing packages without failing tests (compilation errors,
// panics in init, setup) are build failures. Without any test event the
// classification is ambiguous rather than invented.
func evaluateGoTestJSON(exitCode int, stdout, stderr string) evaluation {
	outputs := map[string][]string{} // package/test -> output lines
	var failedTests, failedPkgs, buildFails []string
	for _, line := range strings.Split(stdout, "\n") {
		var ev goTestEvent
		if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		key := ev.Package + " " + ev.Test
		switch ev.Action {
		case "output":
			outputs[key] = append(outputs[key], ev.Output)
		case "build-output":
			outputs["build "+ev.ImportPath] = append(outputs["build "+ev.ImportPath], ev.Output)
		case "build-fail":
			buildFails = append(buildFails, "build "+ev.ImportPath)
		case "fail":
			if ev.Test != "" {
				failedTests = append(failedTests, key)
			} else {
				failedPkgs = append(failedPkgs, key)
			}
		}
	}
	if exitCode == 0 && len(failedTests) == 0 && len(failedPkgs) == 0 {
		return evaluation{outcome: contracts.OutcomeTestsPassed}
	}
	var b strings.Builder
	switch {
	case len(failedTests) > 0:
		fmt.Fprintf(&b, "%d failing test(s):\n", len(failedTests))
		for _, key := range failedTests {
			b.WriteString(strings.Join(outputs[key], ""))
		}
		return evaluation{outcome: contracts.OutcomeTestsFailed, classification: "test", diagnostic: tail(b.String(), maxDiagnostic)}
	case len(buildFails) > 0 || len(failedPkgs) > 0:
		b.WriteString("build or package failure:\n")
		for _, key := range append(buildFails, failedPkgs...) {
			b.WriteString(strings.Join(outputs[key], ""))
		}
		b.WriteString(stderr)
		return evaluation{outcome: contracts.OutcomeTestsFailed, classification: "build", diagnostic: tail(b.String(), maxDiagnostic)}
	default:
		return evaluation{outcome: contracts.OutcomeTestsFailed, classification: "ambiguous", diagnostic: tail(stdout+"\n"+stderr, maxDiagnostic)}
	}
}

// goTestDisplay renders a `go test -json` line for the tools panel.
func goTestDisplay(line string) (string, bool) {
	var ev goTestEvent
	if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil {
		return line, true
	}
	switch ev.Action {
	case "output", "build-output":
		return strings.TrimRight(ev.Output, "\n"), true
	}
	return "", false
}

// tail keeps the last n bytes, cut at a line boundary.
func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return "...(truncated)\n" + s
}
