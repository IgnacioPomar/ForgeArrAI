package runner

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return string(raw)
}

func TestEvaluateGoTestJSON(t *testing.T) {
	ev := evaluateGoTestJSON(1, fixture(t, "test-fail.jsonl"), "")
	assert.Equal(t, contracts.OutcomeTestsFailed, ev.outcome)
	assert.Equal(t, "test", ev.classification)
	assert.Contains(t, ev.diagnostic, "Sum(2, 3) = -1, want 5")

	ev = evaluateGoTestJSON(1, fixture(t, "build-fail.jsonl"), "")
	assert.Equal(t, contracts.OutcomeTestsFailed, ev.outcome)
	assert.Equal(t, "build", ev.classification)
	assert.Contains(t, ev.diagnostic, "undefined: Sum")

	ev = evaluateGoTestJSON(0, `{"Action":"pass","Package":"demo"}`, "")
	assert.Equal(t, contracts.OutcomeTestsPassed, ev.outcome)

	ev = evaluateGoTestJSON(2, "", "go: cannot find main module")
	assert.Equal(t, "ambiguous", ev.classification, "no events: do not invent a classification")
	assert.Contains(t, ev.diagnostic, "cannot find main module")
}

func TestEvaluateExitCode(t *testing.T) {
	assert.Equal(t, contracts.OutcomeTestsPassed, evaluateExitCode(0, "ok", "").outcome)
	ev := evaluateExitCode(1, "out", "err")
	assert.Equal(t, contracts.OutcomeTestsFailed, ev.outcome)
	assert.Equal(t, "ambiguous", ev.classification)
	assert.Contains(t, ev.diagnostic, "err")
}

func TestTailCutsAtLine(t *testing.T) {
	assert.Equal(t, "abc", tail("abc", 10))
	got := tail("line1\nline2\nline3", 8)
	assert.Equal(t, "...(truncated)\nline3", got)
}

func TestHubDropsSlowSubscriberWithoutBlocking(t *testing.T) {
	h := NewHub()
	snapshot, ch, cancel := h.Subscribe()
	defer cancel()
	assert.Len(t, snapshot, 1, "only the status before any line")
	for i := 0; i < subscriberBuf+10; i++ {
		h.Line(PanelAgent, "x")
	}
	n := 0
	for range ch {
		n++
	}
	assert.Equal(t, subscriberBuf, n, "the channel is closed once the subscriber falls behind")

	snapshot, _, cancel2 := h.Subscribe()
	defer cancel2()
	assert.Len(t, snapshot, ringSize+1, "a reconnecting viewer gets the recent buffer")
}

func TestCompactKeepsWhatMatters(t *testing.T) {
	in := "\x1b[31mFAIL\x1b[0m   \n\n\n=== RUN   TestA\nboom\nboom\nboom\n--- PASS: TestB (0.00s)\nPASS\nend\n"
	assert.Equal(t, "FAIL\n\nboom  (x3)\nend", compact(in, 1000))
	assert.Equal(t, "...(truncated)\nend", compact(in, 5))
}

// The diagnostic names the failing tests and drops the progress markers.
func TestGoTestDiagnosticIsCompact(t *testing.T) {
	ev := evaluateGoTestJSON(1, fixture(t, "test-fail.jsonl"), "")
	assert.Contains(t, ev.diagnostic, "1 failing test(s): demo TestSum")
	assert.NotContains(t, ev.diagnostic, "=== RUN")

	var b strings.Builder
	for i := 0; i < 2000; i++ {
		b.WriteString(`{"Action":"output","Package":"p","Test":"TestBig","Output":"line ` + strconv.Itoa(i) + `\n"}` + "\n")
	}
	b.WriteString(`{"Action":"fail","Package":"p","Test":"TestBig"}` + "\n")
	ev = evaluateGoTestJSON(1, b.String(), "")
	assert.LessOrEqual(t, len(ev.diagnostic), maxDiagnostic+20)
	assert.Contains(t, ev.diagnostic, "line 1999", "the end of the output is kept")
}
