package runner

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

func TestSinkWarnsOnceWhenTheServerHasNoTranscripts(t *testing.T) {
	srv := &eventServer{status: http.StatusNotImplemented}
	api := srv.start(t)
	rec := &recorder{}
	sink := newEventSink(api, "r", &contracts.RunnerAction{ID: "wi", Attempt: 1}, slog.New(rec), nil)
	sink.Add("claude", "one")
	require.Error(t, sink.flush(context.Background()))
	sink.Add("claude", "two") // dropped: the sink stopped
	sink.Close()

	warns := rec.all("transcript not published: the server does not store transcripts (is DATABASE_URL set?)")
	require.Len(t, warns, 1)
	assert.Equal(t, slog.LevelWarn, warns[0].level)
	assert.Equal(t, "501", warns[0].attrs["status"])
	assert.Equal(t, 1, srv.calls)
}

func TestSinkWarnsOnceWhenRejected(t *testing.T) {
	srv := &eventServer{status: http.StatusConflict}
	api := srv.start(t)
	rec := &recorder{}
	sink := newEventSink(api, "r", &contracts.RunnerAction{ID: "wi", Attempt: 1}, slog.New(rec), nil)
	sink.Add("claude", "one")
	sink.Close()
	sink.Add("claude", "two")
	require.NoError(t, sink.flush(context.Background()))
	assert.Len(t, rec.messages(), 1)
	assert.Contains(t, rec.messages()[0], "the server rejected it")
}

func TestSinkFlushFailuresAreRateLimited(t *testing.T) {
	srv := &eventServer{status: http.StatusBadGateway}
	api := srv.start(t)
	rec := &recorder{}
	sink := newEventSink(api, "r", &contracts.RunnerAction{ID: "wi", Attempt: 1}, slog.New(rec), nil)
	// Stop the background loop so only the explicit flushes run.
	sink.cancel()
	<-sink.done
	sink.Add("claude", "one")
	for range 3 {
		require.Error(t, sink.flush(context.Background()))
	}
	warns := rec.all("transcript flush failed; retrying")
	require.Len(t, warns, 1, "at most one warning per minute")
	assert.Equal(t, "1", warns[0].attrs["pending_lines"])
	assert.Equal(t, 3, srv.calls)
}

func newBareSink() *eventSink { return &eventSink{wake: make(chan struct{}, 1)} }

func TestEventSinkEstimateCountsEachLineOnce(t *testing.T) {
	var nilSink *eventSink
	assert.Nil(t, nilSink.Estimate(), "a nil sink has no estimate")
	s := newBareSink()
	assert.Nil(t, s.Estimate(), "no prompt, no estimate")

	s.AddPrompt("sys!", "abcdefgh") // 1 + 2 tokens
	s.Add("claude", `{"type":"assistant","message":{"content":[{"type":"text","text":"abcd"}]}}`)
	s.Add("runner", `{"type":"assistant","message":{"content":[{"type":"text","text":"abcdabcd"}]}}`)
	s.Add("tool-stdout", `{"type":"assistant","message":{"content":[{"type":"text","text":"abcdabcd"}]}}`)
	e := s.Estimate()
	require.NotNil(t, e)
	assert.Equal(t, contracts.TokenEstimate{Method: "chars4-v1", InputTokens: 3, OutputTokens: 1}, *e)

	// codex lines are counted too, with the same parser.
	s.Add("codex", `{"type":"user","message":{"content":"abcdabcd"}}`)
	assert.EqualValues(t, 5, s.Estimate().InputTokens)

	s.AddFinalText("zzzzzzzz") // the lines were parsed: the final text adds nothing
	assert.EqualValues(t, 1, s.Estimate().OutputTokens)
}

func TestEventSinkEstimateSeesTheWholeLongLineAndLinesAfterStop(t *testing.T) {
	s := newBareSink()
	s.AddPrompt("", "")
	text := strings.Repeat("a", eventMaxLine+400)
	s.Add("claude", `{"type":"assistant","message":{"content":[{"type":"text","text":"`+text+`"}]}}`)
	assert.EqualValues(t, (len(text)+3)/4, s.Estimate().OutputTokens, "the estimate sees the untruncated line")
	s.mu.Lock()
	assert.Len(t, s.pending[0].Line, eventMaxLine+len("…[truncated by the runner]"), "the transcript line is truncated")
	s.stopped = true
	s.mu.Unlock()
	s.Add("claude", `{"type":"user","message":{"content":"abcd"}}`)
	assert.EqualValues(t, 1, s.Estimate().InputTokens, "lines after the stop still count")
}
