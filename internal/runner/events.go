package runner

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"dor/pkg/client"
	"dor/pkg/contracts"
)

const (
	eventFlushInterval = time.Second
	eventBatchLines    = 200
	eventBatchBytes    = 2 << 20
	eventMaxLine       = 4 << 20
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

	mu      sync.Mutex
	pending []contracts.RunEvent
	size    int
	seq     int
	stopped bool
	wake    chan struct{}
	done    chan struct{}
	cancel  context.CancelFunc
}

func newEventSink(api *client.Runner, runnerID string, action *contracts.RunnerAction) *eventSink {
	ctx, cancel := context.WithCancel(context.Background())
	s := &eventSink{api: api, runnerID: runnerID, workItemID: action.ID, attempt: action.Attempt, wake: make(chan struct{}, 1), done: make(chan struct{}), cancel: cancel}
	go s.loop(ctx)
	return s
}

// Add queues one line of a stream (claude, codex or runner).
func (s *eventSink) Add(stream, line string) {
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
			return err
		}
		if err != nil {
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
		if s.flush(ctx) == nil {
			return
		}
		sleep(ctx, 2*time.Second)
	}
}
