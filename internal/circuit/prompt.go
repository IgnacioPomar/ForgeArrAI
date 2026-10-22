package circuit

import (
	"fmt"
	"strconv"
	"strings"

	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// handoffPlaceholder is left in the rendered prompt for the runner, the only
// one that knows where the handoff goes.
const handoffPlaceholder = "{{handoff_path}}"

// renderPrompt renders the pinned prompt of an agent step into spec: its
// template for a fresh run, the "<key>-fix" template that resumes it with
// feedback. Without a pinned template (the built-in flow, or a step whose
// resume prompt does not exist) the runner builds its built-in prompt.
func (t *execution) renderPrompt(step workflowdef.Step, spec *contracts.AgentSpec, fb *feedback) {
	if step.Prompt == "" {
		return
	}
	if fb.reply() != "" {
		// The runner wraps the response of the person in its own resume
		// prompt; the "-fix" template is for corrections.
		return
	}
	p, ok := t.flow.prompts[step.Prompt]
	if fb != nil {
		p, ok = t.flow.resume[step.Prompt]
	}
	if !ok {
		return
	}
	spec.Prompt, _ = workflowdef.RenderTemplate(p.Content, t.promptVars(spec, fb))
	spec.PromptRef, spec.PromptSha256 = p.Ref, p.Sha256
}

// promptVars are the values of the template variables (see workflows.Variables)
// for an agent step. Everything is derived from the task: the render is
// deterministic.
func (t *execution) promptVars(spec *contracts.AgentSpec, fb *feedback) map[string]string {
	vars := map[string]string{
		"branch":           t.view.Branch,
		"spec":             t.req.Spec,
		"task.index":       "",
		"task.total":       strconv.Itoa(len(t.view.Tasks)),
		"task.title":       "",
		"task.spec":        "",
		"previous_tasks":   "",
		"context_repos":    contextRepos(t.req.ContextRepos),
		"handoff_path":     handoffPlaceholder,
		"test_command":     strings.Join(t.flow.testCommand, " "),
		"tested_commit":    "",
		"round":            strconv.Itoa(t.view.Round),
		"max_corrections":  strconv.Itoa(t.view.MaxCorrections),
		"diagnostics":      "",
		"previous_handoff": "",
		"findings":         "",
		"answers":          "",
		"decision":         "",
	}
	previous := spec.PreviousTasks
	if u := spec.Task; u != nil {
		vars["spec"] = spec.Spec // the story, not the whole plan
		vars["task.index"] = strconv.Itoa(u.Index)
		vars["task.title"] = u.Title
		vars["task.spec"] = strings.TrimSpace(u.Spec)
	} else if t.stage() == workflowdef.StageFinal {
		// The final stage looks back at every unit.
		previous = previousTasks(t, len(t.view.Tasks))
	} else {
		// A task without units is a single unit with the whole spec.
		vars["task.index"], vars["task.total"] = "1", "1"
	}
	vars["previous_tasks"] = previousTasksSection(previous)
	if fb != nil {
		vars["tested_commit"] = fb.testedCommit
		vars["max_corrections"] = strconv.Itoa(fb.max)
		vars["diagnostics"] = fb.diagnostics
		vars["findings"] = fb.findings
		vars["answers"] = fb.answers
		vars["decision"] = fb.decision
		if len(spec.PreviousHandoff) > 0 {
			vars["previous_handoff"] = "## Your previous handoff\n\n```json\n" + string(spec.PreviousHandoff) + "\n```\n"
		}
	}
	return vars
}

// previousTasksSection lists the tasks already done, as the runner does in
// its built-in prompt.
func previousTasksSection(tasks []contracts.TaskSummary) string {
	if len(tasks) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Tasks already done\n\nThey are already committed on this branch; build on them.\n\n")
	for i, p := range tasks {
		fmt.Fprintf(&b, "%d. %s", i+1, p.Title)
		if p.Commit != "" {
			fmt.Fprintf(&b, " (%s)", shortSHA(p.Commit))
		}
		if p.Summary != "" {
			b.WriteString(" — " + p.Summary)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// contextRepos lists the docs and specs repositories of the notebook, which
// the agent may read but must not change.
func contextRepos(repos []contracts.ContextRepo) string {
	if len(repos) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Context repositories\n\nThe notebook of this task also has these repositories. Read them if you need to (clone them outside the current directory); do not change them.\n\n")
	for _, r := range repos {
		fmt.Fprintf(&b, "- %s: %s (branch %s)", r.Role, r.URL, r.Branch)
		if r.Label != "" {
			fmt.Fprintf(&b, " — %s", r.Label)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
