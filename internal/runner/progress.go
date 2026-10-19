package runner

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"dor/pkg/contracts"
)

// Progress modes of the runner console.
const (
	// ProgressEvents logs a summary of every event plus a heartbeat when
	// nothing happens for a while.
	ProgressEvents = "events"
	// ProgressHeartbeat logs only the start, a periodic heartbeat and the end.
	ProgressHeartbeat = "heartbeat"
	// ProgressQuiet logs only the start and the end of each action.
	ProgressQuiet = "quiet"

	DefaultProgressInterval = 30 * time.Second
	// progressTextMax is how much assistant text the console shows.
	progressTextMax = 100
	// progressToolEvery is the minimum gap between two tool output lines.
	progressToolEvery = time.Second
)

// ValidProgressMode reports whether mode is a known progress mode.
func ValidProgressMode(mode string) bool {
	return mode == ProgressEvents || mode == ProgressHeartbeat || mode == ProgressQuiet
}

// Progress reports on the console (through slog) what an action is doing:
// its start, a summary of the transcript events, a heartbeat while it is
// silent, and its end. It reuses the parsing of the panels, so the console
// and the viewer tell the same story.
type Progress struct {
	log      *slog.Logger
	mode     string
	interval time.Duration
	now      func() time.Time

	mu        sync.Mutex
	started   time.Time
	lastEvent time.Time // zero until the first event
	lastBeat  time.Time
	events    int
	// Tool output is rate limited: lastTool is when a line was logged and
	// skipped how many were left out since.
	lastTool time.Time
	skipped  int
	// What a publication reported, for the end line.
	outcome, reason string
	// Metrics summed over the result events seen.
	results int
	cost    float64
	turns   int

	stop chan struct{}
	done chan struct{}
}

func newProgress(log *slog.Logger, mode string, interval time.Duration, now func() time.Time) *Progress {
	if !ValidProgressMode(mode) {
		mode = ProgressEvents
	}
	if interval <= 0 {
		interval = DefaultProgressInterval
	}
	if now == nil {
		now = time.Now
	}
	return &Progress{log: log, mode: mode, interval: interval, now: now}
}

// Start logs the start of the action and, unless quiet, starts the heartbeat.
func (p *Progress) Start(attrs ...any) {
	p.mu.Lock()
	p.started = p.now()
	p.lastBeat = p.started
	p.mu.Unlock()
	p.log.Info("action started", attrs...)
	if p.mode == ProgressQuiet {
		return
	}
	p.stop, p.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(p.done)
		// Checking twice per interval keeps the gap between beats close to
		// the interval despite ticker jitter.
		ticker := time.NewTicker(max(p.interval/2, 10*time.Millisecond))
		defer ticker.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-ticker.C:
				p.tick()
			}
		}
	}()
}

// tick logs "still running" when the action has been silent for an
// interval (in heartbeat mode, every interval).
func (p *Progress) tick() {
	p.mu.Lock()
	now := p.now()
	since := p.lastBeat
	if p.mode == ProgressEvents && p.lastEvent.After(since) {
		since = p.lastEvent
	}
	if p.mode == ProgressQuiet || now.Sub(since) < p.interval {
		p.mu.Unlock()
		return
	}
	p.lastBeat = now
	attrs := []any{"elapsed", now.Sub(p.started).Round(time.Second), "events", p.events}
	if !p.lastEvent.IsZero() {
		attrs = append(attrs, "last_event_ago", now.Sub(p.lastEvent).Round(time.Second))
	}
	p.mu.Unlock()
	p.log.Info("still running", attrs...)
}

// Observe takes one transcript line of a stream (claude, codex, runner,
// tool-stdout or tool-stderr) and, in events mode, logs its summary.
func (p *Progress) Observe(stream, line string) {
	p.mu.Lock()
	now := p.now()
	p.events++
	p.lastEvent = now
	p.mu.Unlock()

	switch stream {
	case "claude":
		p.claude(line)
	case "codex":
		if p.mode == ProgressEvents {
			if msg, ok := renderCodex(line); ok {
				p.log.Info("codex", "msg", truncate(oneLine(msg), progressTextMax))
			}
		}
	case "runner":
		p.runner(line)
	case streamToolStdout, streamToolStderr:
		p.tool(stream, line, now)
	}
}

func (p *Progress) claude(line string) {
	var ev claudeEvent
	if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil {
		return
	}
	if ev.Type == "result" {
		p.mu.Lock()
		p.results++
		p.cost += ev.CostUSD
		p.turns += ev.NumTurns
		p.mu.Unlock()
	}
	if p.mode != ProgressEvents {
		return
	}
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			p.log.Info("session", "session_id", ev.SessionID, "model", ev.Model)
		}
	case "assistant":
		for _, c := range ev.Message.Content {
			switch c.Type {
			case "text":
				if t := strings.TrimSpace(c.Text); t != "" {
					p.log.Info("assistant", "text", truncate(oneLine(t), progressTextMax))
				}
			case "tool_use":
				attrs := []any{"tool", c.Name}
				if key, val := toolArg(c.Input); key != "" {
					attrs = append(attrs, key, val)
				}
				p.log.Info("tool_use", attrs...)
			}
		}
	case "result":
		p.log.Info("result", "subtype", ev.Subtype, "cost", formatCost(ev.CostUSD), "turns", ev.NumTurns)
	}
}

func (p *Progress) runner(line string) {
	if p.mode != ProgressEvents {
		return
	}
	var ev map[string]any
	if json.Unmarshal([]byte(line), &ev) != nil {
		return
	}
	if msg, ok := ev["msg"].(string); ok {
		p.log.Info("runner", "msg", msg)
		return
	}
	attrs := []any{}
	for _, key := range []string{"invocation", "model", "command"} {
		if v, ok := ev[key]; ok && v != "" {
			attrs = append(attrs, key, fmt.Sprint(v))
		}
	}
	if len(attrs) > 0 {
		p.log.Info("invocation", attrs...)
	}
}

// tool logs at most one output line per second; the lines in between are
// counted and reported with the next one as "+N lines".
func (p *Progress) tool(stream, line string, now time.Time) {
	if p.mode != ProgressEvents {
		return
	}
	if stream == streamToolStdout {
		var ok bool
		if line, ok = goTestDisplay(line); !ok {
			return
		}
	}
	if strings.TrimSpace(line) == "" {
		return
	}
	p.mu.Lock()
	if !p.lastTool.IsZero() && now.Sub(p.lastTool) < progressToolEvery {
		p.skipped++
		p.mu.Unlock()
		return
	}
	p.lastTool = now
	skipped := p.skipped
	p.skipped = 0
	p.mu.Unlock()
	attrs := []any{"stream", stream, "line", truncate(line, 200)}
	if skipped > 0 {
		attrs = append(attrs, "skipped", fmt.Sprintf("+%d lines", skipped))
	}
	p.log.Info("tool output", attrs...)
}

// SetOutcome records the outcome of a publication (and why, if it did not
// go through) for the end line.
func (p *Progress) SetOutcome(outcome, reason string) {
	p.mu.Lock()
	p.outcome, p.reason = outcome, reason
	p.mu.Unlock()
}

// Finish stops the heartbeat and logs the end of the action with the
// metrics reported by the agent, if any.
func (p *Progress) Finish(status string) {
	if p.stop != nil {
		close(p.stop)
		<-p.done
		p.stop = nil
	}
	p.mu.Lock()
	attrs := []any{"status", status, "duration", p.now().Sub(p.started).Round(time.Millisecond), "events", p.events}
	if p.outcome != "" {
		attrs = append(attrs, "outcome", p.outcome)
	}
	blocked, reason := p.outcome == contracts.OutcomeBlocked, p.reason
	if p.results > 0 {
		attrs = append(attrs, "cost", formatCost(p.cost), "turns", p.turns)
	}
	skipped := p.skipped
	p.skipped = 0
	p.mu.Unlock()
	if skipped > 0 {
		p.log.Info("tool output", "skipped", fmt.Sprintf("+%d lines", skipped))
	}
	if blocked {
		p.log.Warn("publication blocked", "reason", reason)
	}
	p.log.Info("action finished", attrs...)
}

func formatCost(usd float64) string { return fmt.Sprintf("$%.4f", usd) }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
