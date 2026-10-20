package runner

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"dor/internal/runner/estimate"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

const (
	eventFlushInterval = time.Second
	eventBatchLines    = 200
	eventBatchBytes    = 2 << 20
	eventMaxLine       = 4 << 20
	// eventWarnEvery spaces the warnings about a failing flush.
	eventWarnEvery = time.Minute
)

// Streams of the test output in the transcript.
const (
	streamToolStdout = "tool-stdout"
	streamToolStderr = "tool-stderr"
)

// eventSink publishes the raw transcript of an attempt to the server in
// batches while it runs, so the UI can follow it and it survives the
// runner. A server that is down delays publication; an attempt that lost
// its lease stops it.
type eventSink struct {
	api        *client.Runner
	runnerID   string
	workItemID string
	attempt    int
	log        *slog.Logger
	// tee, when set, also receives every line (e.g. the console progress).
	tee func(stream, line string)

	mu       sync.Mutex
	pending  []contracts.RunEvent
	size     int
	seq      int
	stopped  bool
	lastWarn time.Time
	wake     chan struct{}
	done     chan struct{}
	cancel   context.CancelFunc
	// est counts the LLM content of the attempt (chars4-v1); llm is true once
	// a prompt was registered, i.e. the attempt called an LLM.
	est estimate.Counter
	llm bool
}

func newEventSink(api *client.Runner, runnerID string, action *contracts.RunnerAction, log *slog.Logger, tee func(stream, line string)) *eventSink {
	ctx, cancel := context.WithCancel(context.Background())
	s := &eventSink{api: api, runnerID: runnerID, workItemID: action.ID, attempt: action.Attempt, log: log, tee: tee, wake: make(chan struct{}, 1), done: make(chan struct{}), cancel: cancel}
	go s.loop(ctx)
	return s
}

// Add queues one line of a stream (claude, codex, runner, tool-stdout or
// tool-stderr). A nil sink drops it.
func (s *eventSink) Add(stream, line string) {
	if s == nil {
		return
	}
	if s.tee != nil {
		s.tee(stream, line)
	}
	if stream == "claude" || stream == "codex" {
		s.mu.Lock()
		s.est.AddLine(line)
		s.mu.Unlock()
	}
	if len(line) > eventMaxLine {
		line = line[:eventMaxLine] + "…[truncated by the runner]"
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.seq++
	s.pending = append(s.pending, contracts.RunEvent{Seq: s.seq, Time: time.Now().UTC(), Stream: stream, Line: line})
	s.size += len(line)
	full := len(s.pending) >= eventBatchLines || s.size >= eventBatchBytes
	s.mu.Unlock()
	if full {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *eventSink) loop(ctx context.Context) {
	defer close(s.done)
	ticker := time.NewTicker(eventFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
		s.flush(ctx)
	}
}

// flush sends everything pending; on a transient error the lines stay
// queued for the next attempt.
func (s *eventSink) flush(ctx context.Context) error {
	for {
		s.mu.Lock()
		if s.stopped || len(s.pending) == 0 {
			s.mu.Unlock()
			return nil
		}
		n, size := 0, 0
		for n < len(s.pending) && n < eventBatchLines && (n == 0 || size+len(s.pending[n].Line) < eventBatchBytes) {
			size += len(s.pending[n].Line)
			n++
		}
		batch := append([]contracts.RunEvent(nil), s.pending[:n]...)
		s.mu.Unlock()

		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.api.Events(callCtx, contracts.EventsRequest{RunnerID: s.runnerID, WorkItemID: s.workItemID, Attempt: s.attempt, Events: batch})
		cancel()
		var apiErr *client.APIError
		// A server without transcripts (501) will not take them later either.
		if errors.As(err, &apiErr) && (apiErr.Permanent() || apiErr.Status == http.StatusNotImplemented) {
			s.mu.Lock()
			s.stopped, s.pending = true, nil
			s.mu.Unlock()
			s.warnStopped(apiErr)
			return err
		}
		if err != nil {
			s.warnFailed(ctx, err)
			return err
		}
		s.mu.Lock()
		s.pending = s.pending[n:]
		s.size -= size
		s.mu.Unlock()
	}
}

// Close publishes what is left, retrying for a while, and stops the sink.
func (s *eventSink) Close() {
	s.cancel()
	<-s.done
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for ctx.Err() == nil {
		if s.flush(ctx) == nil || s.isStopped() {
			return
		}
		sleep(ctx, 2*time.Second)
	}
}

// warnStopped tells, once per sink, that the transcript of the attempt will
// not be published.
func (s *eventSink) warnStopped(apiErr *client.APIError) {
	if apiErr.Status == http.StatusNotImplemented {
		s.log.Warn("transcript not published: the server does not store transcripts (is DATABASE_URL set?)", "status", apiErr.Status)
		return
	}
	s.log.Warn("transcript not published: the server rejected it; the rest of the attempt is not sent", "status", apiErr.Status, "code", apiErr.Code, "error", apiErr)
}

// warnFailed reports a failed flush at most once per eventWarnEvery; the
// lines stay queued. Flushes cut short by Close are not reported.
func (s *eventSink) warnFailed(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	now := time.Now()
	if !s.lastWarn.IsZero() && now.Sub(s.lastWarn) < eventWarnEvery {
		s.mu.Unlock()
		return
	}
	s.lastWarn = now
	pending := len(s.pending)
	s.mu.Unlock()
	s.log.Warn("transcript flush failed; retrying", "error", err, "pending_lines", pending)
}

func (s *eventSink) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// AddPrompt registers the prompts of an LLM invocation as input of the
// estimate. A nil sink drops it.
func (s *eventSink) AddPrompt(systemPrompt, prompt string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.est.AddPrompt(systemPrompt, prompt)
	s.llm = true
	s.mu.Unlock()
}

// AddFinalText counts the final message of a CLI whose lines the estimate
// could not parse (codex) as output; it does nothing when they were.
func (s *eventSink) AddFinalText(text string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.est.Parsed() {
		s.est.AddOutput(text)
	}
	s.mu.Unlock()
}

// Estimate is the chars4-v1 estimate of the LLM content of the attempt, nil
// when it called no LLM.
func (s *eventSink) Estimate() *contracts.TokenEstimate {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.llm {
		return nil
	}
	e := s.est.Estimate()
	return &e
}
