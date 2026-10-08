package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

// Panels shown by the viewer.
const (
	PanelAgent = "agent"
	PanelTools = "tools"
)

// Status is the state shown in the viewer's status bar.
type Status struct {
	TaskID         string `json:"task_id,omitempty"`
	SessionID      string `json:"session_id,omitempty"`
	StepID         string `json:"step_id,omitempty"`
	State          string `json:"state"`
	Round          int    `json:"round"`
	MaxCorrections int    `json:"max_corrections"`
	AgentState     string `json:"agent_state,omitempty"`
	ToolState      string `json:"tool_state,omitempty"`
}

// Event is one line of a panel or a status update, sent as one JSON line.
type Event struct {
	Time   time.Time `json:"time"`
	Panel  string    `json:"panel,omitempty"`
	Line   string    `json:"line,omitempty"`
	Status *Status   `json:"status,omitempty"`
}

const (
	ringSize      = 2000
	subscriberBuf = 4096
)

// Hub fans worker output out to viewers. Publishing never blocks: a viewer
// that falls behind is disconnected and gets the recent buffer on reconnect.
type Hub struct {
	mu     sync.Mutex
	rings  map[string][]Event
	status Status
	subs   map[chan Event]struct{}
	clock  func() time.Time
}

func NewHub() *Hub {
	return &Hub{rings: map[string][]Event{}, subs: map[chan Event]struct{}{}, clock: time.Now, status: Status{State: "starting"}}
}

// Line appends a line to a panel.
func (h *Hub) Line(panel, line string) {
	h.publish(Event{Time: h.clock(), Panel: panel, Line: line})
}

// UpdateStatus applies fn to the current status and publishes it.
func (h *Hub) UpdateStatus(fn func(*Status)) {
	h.mu.Lock()
	fn(&h.status)
	st := h.status
	h.mu.Unlock()
	h.publish(Event{Time: h.clock(), Status: &st})
}

func (h *Hub) publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ev.Panel != "" {
		ring := append(h.rings[ev.Panel], ev)
		if len(ring) > ringSize {
			ring = ring[len(ring)-ringSize:]
		}
		h.rings[ev.Panel] = ring
	}
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Subscribe returns the recent events and a channel of new ones. The channel
// is closed when the subscriber falls behind or cancels.
func (h *Hub) Subscribe() ([]Event, chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var snapshot []Event
	for _, panel := range []string{PanelAgent, PanelTools} {
		snapshot = append(snapshot, h.rings[panel]...)
	}
	st := h.status
	snapshot = append(snapshot, Event{Time: h.clock(), Status: &st})
	ch := make(chan Event, subscriberBuf)
	h.subs[ch] = struct{}{}
	cancel := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
	}
	return snapshot, ch, cancel
}

// Serve accepts viewers on a Unix socket until ctx ends.
func (h *Hub) Serve(ctx context.Context, socketPath string) error {
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	_ = os.Chmod(socketPath, 0o600)
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				_ = os.Remove(socketPath)
				return nil
			}
			return err
		}
		go h.serveConn(ctx, conn)
	}
}

func (h *Hub) serveConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	snapshot, ch, cancel := h.Subscribe()
	defer cancel()
	w := bufio.NewWriter(conn)
	enc := json.NewEncoder(w)
	for _, ev := range snapshot {
		if enc.Encode(ev) != nil {
			return
		}
	}
	if w.Flush() != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if enc.Encode(ev) != nil {
				return
			}
			// Drain what is queued before flushing.
			for drained := false; !drained; {
				select {
				case ev, ok := <-ch:
					if !ok {
						_ = w.Flush()
						return
					}
					if enc.Encode(ev) != nil {
						return
					}
				default:
					drained = true
				}
			}
			if w.Flush() != nil {
				return
			}
		}
	}
}

// lineWriter turns written bytes into panel lines and also copies them to a
// log file. transform may rewrite or drop (return "", false) a line.
type lineWriter struct {
	hub       *Hub
	panel     string
	file      *os.File
	buf       []byte
	transform func(string) (string, bool)
	// observe receives every raw line, before transform.
	observe func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	if w.file != nil {
		if _, err := w.file.Write(p); err != nil {
			return 0, err
		}
	}
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.emit(string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

func (w *lineWriter) Flush() {
	if len(w.buf) > 0 {
		w.emit(string(w.buf))
		w.buf = nil
	}
}

func (w *lineWriter) emit(line string) {
	if w.observe != nil {
		w.observe(line)
	}
	if w.transform != nil {
		var ok bool
		if line, ok = w.transform(line); !ok {
			return
		}
	}
	w.hub.Line(w.panel, line)
}
