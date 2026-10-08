package runner

import (
	"os"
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
