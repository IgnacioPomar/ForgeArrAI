package runner

import (
	"context"
	"log/slog"
	"net/http"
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
