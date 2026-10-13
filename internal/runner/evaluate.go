package runner

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"dor/pkg/contracts"
)

// maxDiagnostic caps the diagnostic an agent gets back: the extract that
// matters, not the log (the full one stays in LogsRef).
const maxDiagnostic = 8 << 10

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
		diagnostic:     compact(stdout+"\n"+stderr, maxDiagnostic),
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
		fmt.Fprintf(&b, "%d failing test(s): %s\n", len(failedTests), strings.Join(failedTests, ", "))
		for _, key := range failedTests {
			b.WriteString(strings.Join(outputs[key], ""))
		}
		return evaluation{outcome: contracts.OutcomeTestsFailed, classification: "test", diagnostic: compact(b.String(), maxDiagnostic)}
	case len(buildFails) > 0 || len(failedPkgs) > 0:
		b.WriteString("build or package failure:\n")
		for _, key := range append(buildFails, failedPkgs...) {
			b.WriteString(strings.Join(outputs[key], ""))
		}
		b.WriteString(stderr)
		return evaluation{outcome: contracts.OutcomeTestsFailed, classification: "build", diagnostic: compact(b.String(), maxDiagnostic)}
	default:
		return evaluation{outcome: contracts.OutcomeTestsFailed, classification: "ambiguous", diagnostic: compact(stdout+"\n"+stderr, maxDiagnostic)}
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

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// goTestNoise are the `go test` lines that carry no information for whoever
// fixes the failure: the progress markers.
var goTestNoise = regexp.MustCompile(`^\s*(=== (RUN|PAUSE|CONT|NAME)\b|--- PASS\b|PASS$)`)

// compact reduces command output to the extract worth sending back to an
// agent: no colour codes, progress markers or blank runs, consecutive
// repeated lines collapsed into one with a count, and at most the last n
// bytes.
func compact(s string, n int) string {
	s = ansiEscape.ReplaceAllString(s, "")
	var out []string
	repeats := 0
	prev := ""
	flush := func() {
		if repeats > 1 {
			out[len(out)-1] += fmt.Sprintf("  (x%d)", repeats)
		}
		repeats = 0
	}
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, " \t\r")
		if goTestNoise.MatchString(line) {
			continue
		}
		if line == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		if repeats > 0 && line != "" && line == prev {
			repeats++
			continue
		}
		flush()
		out = append(out, line)
		prev, repeats = line, 1
	}
	flush()
	return tail(strings.Join(out, "\n"), n)
}
