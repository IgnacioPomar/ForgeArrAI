package circuit

import (
	"slices"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// inPrompt stands in the skills of the instructions for what the prompt of the
// step carries: the instructions never repeat the specification, the work done
// or the feedback.
const inPrompt = "(see the prompt)"

// instructions are the standing instructions of an agent step: the skills
// active in it and what people said, while the story was planned and when the
// execution paused for them. nil when there is nothing to say.
func (t *execution) instructions(step workflowdef.Step, spec *contracts.AgentSpec, fb *feedback) *contracts.AgentInstructions {
	in := &contracts.AgentInstructions{StoryID: t.req.StoryID, Skills: t.activeSkills(step, spec, fb)}
	if spec.Task != nil {
		in.TaskID = spec.Task.ID
	}
	if c := t.req.StoryContext; c != nil {
		in.Notes, in.Answers, in.Decisions = slices.Clone(c.Notes), slices.Clone(c.Answers), slices.Clone(c.Decisions)
	}
	said := t.view.SaidWhileRunning()
	in.Notes = append(in.Notes, said.Notes...)
	in.Answers = append(in.Answers, said.Answers...)
	in.Decisions = append(in.Decisions, said.Decisions...)
	if len(in.Skills)+len(in.Notes)+len(in.Answers)+len(in.Decisions) == 0 {
		return nil
	}
	return in
}

// activeSkills are the pinned skill of the step and, when the step resumes
// with feedback, the one of its correction.
func (t *execution) activeSkills(step workflowdef.Step, spec *contracts.AgentSpec, fb *feedback) []contracts.AppliedSkill {
	if step.Prompt == "" {
		return nil
	}
	var pinned []contracts.PinnedPrompt
	if p, ok := t.flow.prompts[step.Prompt]; ok {
		pinned = append(pinned, p)
	}
	if p, ok := t.flow.resume[step.Prompt]; ok && fb != nil && fb.reply() == "" {
		pinned = append(pinned, p)
	}
	vars := t.promptVars(spec, nil)
	for _, k := range []string{"spec", "task.spec", "previous_tasks", "context_repos", "handoff_path",
		"tested_commit", "diagnostics", "previous_handoff", "findings", "answers", "decision"} {
		vars[k] = inPrompt
	}
	var out []contracts.AppliedSkill
	for _, p := range pinned {
		content, _ := workflowdef.RenderTemplate(p.Content, vars)
		out = append(out, contracts.AppliedSkill{Ref: p.Ref, Sha256: p.Sha256, Content: content})
	}
	return out
}
