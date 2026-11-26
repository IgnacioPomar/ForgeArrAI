package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// AgentInstructions are what holds for every call on a Task: the skills
// applied to the step and what the people said. Render is the file the runner
// writes.
type AgentInstructions struct {
	// StoryID and TaskID name the file; TaskID is empty for an execution
	// without Tasks.
	StoryID string         `json:"story_id,omitempty"`
	TaskID  string         `json:"task_id,omitempty"`
	Skills  []AppliedSkill `json:"skills,omitempty"`
	StoryContext
}

// AppliedSkill is a skill active in a step: the reference and the hash of its
// pinned template, and its text without the context the prompt carries.
type AppliedSkill struct {
	Ref     string `json:"skill_ref"`
	Sha256  string `json:"sha256"`
	Content string `json:"content"`
}

// StoryContext is what people said about the work: their notes, the questions
// they answered and the decisions they took.
type StoryContext struct {
	Notes     []string           `json:"notes,omitempty"`
	Answers   []AnsweredQuestion `json:"answers,omitempty"`
	Decisions []string           `json:"decisions,omitempty"`
}

// AnsweredQuestion is a question and what was answered.
type AnsweredQuestion struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// SaidWhileRunning is what people said while the execution ran, and while the
// ones it replaces did: their answers to the questions of the agents and their
// decisions on its pauses, in order. A stop says nothing to an agent.
func (v ExecutionView) SaidWhileRunning() StoryContext {
	var said StoryContext
	if c := v.InheritedContext; c != nil {
		said.Notes, said.Answers, said.Decisions = slices.Clone(c.Notes), slices.Clone(c.Answers), slices.Clone(c.Decisions)
	}
	for _, p := range v.PauseHistory {
		r := p.Response
		if r == nil || r.Decision == DecisionStop {
			continue
		}
		for i, q := range p.Questions {
			if i < len(r.Answers) {
				said.Answers = append(said.Answers, AnsweredQuestion{Question: q, Answer: r.Answers[i]})
			}
		}
		decide := func(r ExecutionHumanResponse) {
			var parts []string
			if p.Redesign != nil && r.Decision != "" {
				parts = append(parts, "redesign requested ("+strconv.Quote(p.Redesign.Reason)+"): "+r.Decision)
			}
			if note := strings.TrimSpace(r.Note); note != "" {
				parts = append(parts, note)
			}
			if len(parts) > 0 {
				said.Decisions = append(said.Decisions, p.StepID+": "+strings.Join(parts, " — "))
			}
		}
		decide(*r)
		for _, change := range p.Changes {
			decide(change)
		}
	}
	return said
}

// SkillRefs lists the references of the skills applied, comma separated.
func (i *AgentInstructions) SkillRefs() string {
	if i == nil {
		return ""
	}
	refs := make([]string, 0, len(i.Skills))
	for _, s := range i.Skills {
		refs = append(refs, s.Ref)
	}
	return strings.Join(refs, ",")
}

// Render is the Markdown of the instructions file. It depends only on i.
func (i *AgentInstructions) Render() string {
	var b strings.Builder
	b.WriteString("# Instructions for this task\n")
	if len(i.Skills) > 0 {
		b.WriteString("\n## Skills\n")
		for _, s := range i.Skills {
			fmt.Fprintf(&b, "\n### %s (sha256 %s)\n\n%s\n", s.Ref, s.Sha256, strings.TrimSpace(s.Content))
		}
	}
	list := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n## %s\n\n", title)
		for _, item := range items {
			b.WriteString("- " + indentItem(item) + "\n")
		}
	}
	list("Notes of the user (the most recent wins)", i.Notes)
	if len(i.Answers) > 0 {
		b.WriteString("\n## Questions and answers\n\n")
		for _, a := range i.Answers {
			fmt.Fprintf(&b, "- %s\n  Answer: %s\n", indentItem(a.Question), indentItem(a.Answer))
		}
	}
	list("Decisions of people", i.Decisions)
	return b.String()
}

// Sha256 is the hash of the rendered file.
func (i *AgentInstructions) Sha256() string {
	sum := sha256.Sum256([]byte(i.Render()))
	return hex.EncodeToString(sum[:])
}

func indentItem(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n  ")
}
