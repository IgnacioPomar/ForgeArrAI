package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/client"
	"dor/pkg/contracts"
)

// logRecord is one console line: its message and attributes as text.
type logRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

// recorder is a slog handler that keeps the records for assertions.
type recorder struct {
	mu      sync.Mutex
	records []logRecord
}

func (r *recorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *recorder) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *recorder) WithGroup(string) slog.Handler            { return r }
func (r *recorder) Handle(_ context.Context, rec slog.Record) error {
	attrs := map[string]string{}
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	r.mu.Lock()
	r.records = append(r.records, logRecord{level: rec.Level, msg: rec.Message, attrs: attrs})
	r.mu.Unlock()
	return nil
}

func (r *recorder) all(msg string) []logRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []logRecord
	for _, rec := range r.records {
		if rec.msg == msg {
			out = append(out, rec)
		}
	}
	return out
}

func (r *recorder) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, rec := range r.records {
		out = append(out, rec.msg)
	}
	return out
}

// fakeClock is a clock the test moves by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// newTestProgress uses an interval long enough for the real ticker never to
// fire during the test: beats come from explicit ticks.
func newTestProgress(mode string) (*Progress, *recorder, *fakeClock) {
	rec := &recorder{}
	clock := &fakeClock{now: time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)}
	return newProgress(slog.New(rec), mode, 30*time.Second, clock.Now), rec, clock
}

func feedFile(t *testing.T, p *Progress, stream, path string) {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		p.Observe(stream, sc.Text())
	}
	require.NoError(t, sc.Err())
}

func TestProgressSummarizesClaudeEvents(t *testing.T) {
	p, rec, _ := newTestProgress(ProgressEvents)
	p.Start("kind", "plan")
	feedFile(t, p, "claude", "testdata/claude-plan-round2.jsonl")
	p.Finish("succeeded")

	assert.Equal(t, "action started", rec.messages()[0])
	assert.Equal(t, "plan", rec.records[0].attrs["kind"])

	tools := rec.all("tool_use")
	require.NotEmpty(t, tools)
	assert.Equal(t, "Agent", tools[0].attrs["tool"])
	assert.Equal(t, "Verify repository layout", tools[0].attrs["desc"])

	texts := rec.all("assistant")
	require.NotEmpty(t, texts)
	for _, r := range texts {
		assert.LessOrEqual(t, len(r.attrs["text"]), progressTextMax+len("…"))
		assert.NotContains(t, r.attrs["text"], "\n")
	}

	results := rec.all("result")
	require.Len(t, results, 2)
	assert.Equal(t, "$0.2658", results[0].attrs["cost"])
	assert.Equal(t, "4", results[0].attrs["turns"])

	finished := rec.all("action finished")
	require.Len(t, finished, 1)
	assert.Equal(t, "succeeded", finished[0].attrs["status"])
	assert.Equal(t, "$0.5754", finished[0].attrs["cost"])
	assert.Equal(t, "7", finished[0].attrs["turns"])
	assert.Equal(t, "28", finished[0].attrs["events"])
}

func TestProgressToolUseArguments(t *testing.T) {
	p, rec, _ := newTestProgress(ProgressEvents)
	// The lines fake-claude.sh writes, plus a Bash call.
	p.Observe("claude", `{"type":"system","subtype":"init","session_id":"s-1","model":"fake"}`)
	p.Observe("claude", `{"type":"assistant","message":{"content":[{"type":"text","text":"Writing sum.go"},{"type":"tool_use","name":"Write","input":{"file_path":"sum.go"}}]}}`)
	p.Observe("claude", `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./...","description":"Run tests"}}]}}`)
	p.Observe("claude", "not json")

	assert.Equal(t, []string{"session", "assistant", "tool_use", "tool_use"}, rec.messages())
	tools := rec.all("tool_use")
	assert.Equal(t, map[string]string{"tool": "Write", "file": "sum.go"}, tools[0].attrs)
	assert.Equal(t, map[string]string{"tool": "Bash", "cmd": "go test ./..."}, tools[1].attrs)
	assert.Equal(t, "Writing sum.go", rec.all("assistant")[0].attrs["text"])
}

func TestProgressHeartbeat(t *testing.T) {
	p, rec, clock := newTestProgress(ProgressEvents)
	p.Start()
	defer p.Finish("succeeded")

	clock.Advance(10 * time.Second)
	p.Observe("runner", `{"type":"runner","invocation":"implement-0"}`)
	clock.Advance(25 * time.Second)
	p.tick()
	assert.Empty(t, rec.all("still running"), "an event 25s ago keeps it quiet")

	clock.Advance(5 * time.Second)
	p.tick()
	beats := rec.all("still running")
	require.Len(t, beats, 1)
	assert.Equal(t, "40s", beats[0].attrs["elapsed"])
	assert.Equal(t, "1", beats[0].attrs["events"])
	assert.Equal(t, "30s", beats[0].attrs["last_event_ago"])

	clock.Advance(10 * time.Second)
	p.tick()
	assert.Len(t, rec.all("still running"), 1, "beats are an interval apart")
	clock.Advance(20 * time.Second)
	p.tick()
	assert.Len(t, rec.all("still running"), 2)
}

func TestProgressHeartbeatWithoutEvents(t *testing.T) {
	p, rec, clock := newTestProgress(ProgressEvents)
	p.Start()
	clock.Advance(31 * time.Second)
	p.tick()
	beats := rec.all("still running")
	require.Len(t, beats, 1)
	assert.Equal(t, "0", beats[0].attrs["events"])
	assert.NotContains(t, beats[0].attrs, "last_event_ago")
	p.Finish("failed")
}

func TestProgressHeartbeatMode(t *testing.T) {
	p, rec, clock := newTestProgress(ProgressHeartbeat)
	p.Start()
	for range 3 {
		clock.Advance(10 * time.Second)
		p.Observe("claude", `{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}`)
		p.Observe(streamToolStdout, "ok demo")
	}
	p.tick()
	p.Observe("claude", `{"type":"result","subtype":"success","total_cost_usd":0.5,"num_turns":2}`)
	p.Finish("succeeded")
	// Events are not shown, but the heartbeat beats even while they flow.
	assert.Equal(t, []string{"action started", "still running", "action finished"}, rec.messages())
	assert.Equal(t, "6", rec.all("still running")[0].attrs["events"])
	assert.Equal(t, "$0.5000", rec.all("action finished")[0].attrs["cost"])
}

func TestProgressQuietMode(t *testing.T) {
	p, rec, clock := newTestProgress(ProgressQuiet)
	p.Start()
	p.Observe("claude", `{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}`)
	clock.Advance(time.Hour)
	p.tick()
	p.Finish("succeeded")
	assert.Equal(t, []string{"action started", "action finished"}, rec.messages())
	assert.Equal(t, "1h0m0s", rec.all("action finished")[0].attrs["duration"])
}

func TestProgressRateLimitsToolOutput(t *testing.T) {
	p, rec, clock := newTestProgress(ProgressEvents)
	p.Start()
	p.Observe(streamToolStdout, `{"Action":"start","Package":"demo"}`) // not output: dropped
	for i := range 5 {
		p.Observe(streamToolStdout, fmt.Sprintf(`{"Action":"output","Package":"demo","Output":"line %d\n"}`, i))
	}
	clock.Advance(time.Second)
	p.Observe(streamToolStderr, "warning: slow")
	p.Observe(streamToolStderr, "")
	p.Observe(streamToolStderr, "more")
	p.Finish("tests_passed")

	out := rec.all("tool output")
	require.Len(t, out, 3)
	assert.Equal(t, map[string]string{"stream": streamToolStdout, "line": "line 0"}, out[0].attrs)
	assert.Equal(t, map[string]string{"stream": streamToolStderr, "line": "warning: slow", "skipped": "+4 lines"}, out[1].attrs)
	assert.Equal(t, map[string]string{"skipped": "+1 lines"}, out[2].attrs, "the lines left out are counted at the end")
	assert.Equal(t, "tests_passed", rec.all("action finished")[0].attrs["status"])
}

func TestProgressTruncatesText(t *testing.T) {
	p, rec, _ := newTestProgress(ProgressEvents)
	long := strings.Repeat("palabra ", 40)
	raw, err := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "línea\n" + long}}}})
	require.NoError(t, err)
	p.Observe("claude", string(raw))
	text := rec.all("assistant")[0].attrs["text"]
	assert.True(t, strings.HasPrefix(text, "línea palabra"))
	assert.True(t, strings.HasSuffix(text, "…"))
	assert.Len(t, text, progressTextMax+len("…"))
}

// eventServer records the transcript lines the runner publishes; status
// is the answer to every request.
type eventServer struct {
	mu     sync.Mutex
	status int
	calls  int
	events []contracts.RunEvent
}

func (s *eventServer) start(t *testing.T) *client.Runner {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req contracts.EventsRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls++
		if s.status != 0 {
			w.WriteHeader(s.status)
			_, _ = w.Write([]byte(`{"error":"x"}`))
			return
		}
		s.events = append(s.events, req.Events...)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(ts.Close)
	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)
	return api
}

func TestToolOutputIsTruncatedPerStep(t *testing.T) {
	srv := &eventServer{}
	api := srv.start(t)
	var teed []string
	var mu sync.Mutex
	sink := newEventSink(api, "r", &contracts.RunnerAction{ID: "wi", Attempt: 1}, slog.New(slog.DiscardHandler), func(stream, _ string) {
		mu.Lock()
		teed = append(teed, stream)
		mu.Unlock()
	})
	publish := toolPublisher(sink, 25)
	stdout, stderr := publish(streamToolStdout), publish(streamToolStderr)
	stdout("0123456789") // 11 bytes with the newline
	stderr("0123456789") // 22
	stdout("0123456789") // 33: over the limit
	stderr("0123456789")
	sink.Close()

	require.Len(t, srv.events, 3)
	assert.Equal(t, streamToolStdout, srv.events[0].Stream)
	assert.Equal(t, streamToolStderr, srv.events[1].Stream)
	assert.Equal(t, "runner", srv.events[2].Stream)
	assert.JSONEq(t, `{"type":"runner","msg":"output truncated","limit_bytes":25}`, srv.events[2].Line)
	assert.Equal(t, []string{streamToolStdout, streamToolStderr, "runner"}, teed, "the tee sees what is published")
}

// P2.log: a publication's end line carries its outcome, and a blocked one
// also logs a warning with the reason.
func TestProgressFinishShowsThePublicationOutcome(t *testing.T) {
	p, rec, _ := newTestProgress(ProgressQuiet)
	p.Start()
	p.SetOutcome(contracts.OutcomeBlocked, "main tiene archivos sin seguimiento: x.go")
	p.Finish("succeeded")

	end := rec.all("action finished")
	require.Len(t, end, 1)
	assert.Equal(t, contracts.OutcomeBlocked, end[0].attrs["outcome"])
	warn := rec.all("publication blocked")
	require.Len(t, warn, 1)
	assert.Equal(t, slog.LevelWarn, warn[0].level)
	assert.Contains(t, warn[0].attrs["reason"], "x.go")

	p, rec, _ = newTestProgress(ProgressQuiet)
	p.Start()
	p.SetOutcome(contracts.OutcomeIntegrated, "")
	p.Finish("succeeded")
	assert.Equal(t, contracts.OutcomeIntegrated, rec.all("action finished")[0].attrs["outcome"])
	assert.Empty(t, rec.all("publication blocked"))

	p, rec, _ = newTestProgress(ProgressQuiet)
	p.Start()
	p.Finish("succeeded")
	assert.NotContains(t, rec.all("action finished")[0].attrs, "outcome")
}
