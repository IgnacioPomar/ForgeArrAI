package circuit

import (
	"encoding/json"
	"strings"
	"sync/atomic"

	"dor/pkg/contracts"
)

// DefaultSummaryBudget is the size in characters of the summaries of the work
// already done that an agent gets (see SetSummaryBudget).
const DefaultSummaryBudget = 12000

// compactedSummary is the longest first sentence kept of a compacted summary.
const compactedSummary = 200

// summaryBudget is the budget in force; the circuit is a singleton of the
// server, and the tasks restored from the store read it too.
var summaryBudget atomic.Int64

// SetSummaryBudget sets how many characters the summaries of the tasks done
// may take in the prompt of an agent; zero or less restores the default.
func SetSummaryBudget(n int) {
	if n <= 0 {
		n = DefaultSummaryBudget
	}
	summaryBudget.Store(int64(n))
}

// previousTasks gives the agent the work already done in the first n leaves:
// title, commit and the whole summary of their handoff. When the summaries
// do not fit the budget the oldest ones are compacted to title, commit and
// their first sentence; those of the current task (its subtasks already done)
// and of the one before it are always kept whole.
func previousTasks(t *execution, n int) []contracts.TaskSummary {
	budget := int(summaryBudget.Load())
	if budget <= 0 {
		budget = DefaultSummaryBudget
	}
	n = min(n, len(t.view.Tasks))
	out := make([]contracts.TaskSummary, 0, n)
	size := 0
	for _, u := range t.view.Tasks[:n] {
		var h struct {
			Summary string `json:"summary"`
		}
		_ = json.Unmarshal(u.Handoff, &h)
		s := contracts.TaskSummary{ID: u.ID, Title: u.Title, Commit: u.Commit, Summary: strings.TrimSpace(h.Summary)}
		size += summarySize(s)
		out = append(out, s)
	}
	if size <= budget {
		return out
	}
	keep := t.wholeSummaries(n)
	// Oldest first: compact to the first sentence, then to title and commit.
	for _, whole := range []func(string) string{firstSentence, func(string) string { return "" }} {
		for i := range out {
			if size <= budget {
				return out
			}
			if keep[t.taskGroup(i)] {
				continue
			}
			before := summarySize(out[i])
			out[i].Summary = whole(out[i].Summary)
			size -= before - summarySize(out[i])
		}
	}
	// Last resort: the whole summaries of the current and previous task are
	// cut, oldest first, to what the budget leaves.
	for i := range out {
		if size <= budget {
			break
		}
		before := summarySize(out[i])
		room := max(len([]rune(out[i].Summary))-(size-budget), compactedSummary)
		if r := []rune(out[i].Summary); len(r) > room {
			out[i].Summary = string(r[:room]) + "…"
		}
		size -= before - summarySize(out[i])
	}
	// Still over (many tasks): the oldest entries go.
	for len(out) > 1 && size > budget {
		size -= summarySize(out[0])
		out = out[1:]
	}
	return out
}

func summarySize(s contracts.TaskSummary) int {
	return len(s.Title) + len(s.Summary) + len(s.Commit) + 16
}

// taskGroup is the task a leaf belongs to: its parent, or itself.
func (t *execution) taskGroup(i int) string {
	if i < len(t.req.Tasks) && t.req.Tasks[i].ParentTaskID != "" {
		return t.req.Tasks[i].ParentTaskID
	}
	return t.view.Tasks[i].ID
}

// wholeSummaries are the tasks whose summaries are never compacted: the
// current one and the last one before it among the first n leaves.
func (t *execution) wholeSummaries(n int) map[string]bool {
	keep := map[string]bool{}
	current := ""
	if t.view.CurrentTask >= 0 && t.view.CurrentTask < len(t.view.Tasks) && t.view.CurrentTask <= n {
		current = t.taskGroup(t.view.CurrentTask)
		keep[current] = true
	}
	for i := n - 1; i >= 0; i-- {
		if g := t.taskGroup(i); g != current {
			keep[g] = true
			break
		}
	}
	return keep
}

// firstSentence is the first line of s up to its first full stop, cut at
// compactedSummary characters.
func firstSentence(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	if r := []rune(s); len(r) > compactedSummary {
		s = string(r[:compactedSummary]) + "…"
	}
	return s
}

// storyMax is the longest story given to a task agent when it has to be
// taken from the plan.
const storyMax = 800

// storyOf is what the agent of a task knows of the story: its summary or,
// in an execution that has none (created through the API, or before the
// summary existed), the head of the plan up to its first section, bounded.
// It is never the whole plan.
func storyOf(req contracts.CreateExecutionRequest) string {
	if s := strings.TrimSpace(req.StorySummary); s != "" {
		return s
	}
	s := strings.TrimSpace(req.Spec)
	if i := strings.Index(s, "\n## "); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if r := []rune(s); len(r) > storyMax {
		s = strings.TrimSpace(string(r[:storyMax])) + "…"
	}
	return s
}
