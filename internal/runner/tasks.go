package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"dor/pkg/contracts"
)

// agentHeader is the panel line that opens an agent intervention: the task,
// model and effort when the task has tasks.
func agentHeader(verb string, action *contracts.RunnerAction) string {
	spec := action.Agent
	if spec.Task == nil {
		return fmt.Sprintf("━━ %s · ronda %d · sesión %s", verb, action.Round, short(spec.SessionID))
	}
	model, effort := spec.Model, spec.Effort
	if model == "" {
		model = "por defecto"
	}
	if effort == "" {
		effort = "por defecto"
	}
	return fmt.Sprintf("━━ %s · Task %d/%d · %s/%s · ronda %d · sesión %s — %s", verb, spec.Task.Index, spec.Task.Total, model, effort, action.Round, short(spec.SessionID), spec.Task.Title)
}

func taskLabel(u *contracts.AgentTask) string {
	if u == nil {
		return ""
	}
	return fmt.Sprintf("%d/%d %s", u.Index, u.Total, u.ID)
}

// claudeHelp returns the output of `claude --help`, read once per worker.
func (w *Worker) claudeHelp(ctx context.Context) string {
	w.helpOnce.Do(func() {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, w.cfg.ClaudeBin, "--help").CombinedOutput()
		if err != nil {
			w.log.Warn("claude --help failed; effort goes through --settings", "error", err)
		}
		w.help = string(out)
	})
	return w.help
}

// effortArgs passes the effort level to Claude Code: --effort when the
// installed CLI lists it in its help, otherwise the effortLevel setting.
func effortArgs(help, effort string) []string {
	if strings.Contains(help, "--effort") {
		return []string{"--effort", effort}
	}
	settings, _ := json.Marshal(map[string]string{"effortLevel": effort})
	return []string{"--settings", string(settings)}
}

// squashTask leaves exactly one commit of the task on top of base: several
// commits are squashed into one with the message of the first. A merge or
// a HEAD that does not descend from base is an invalid delivery. It returns
// the resulting HEAD. The branch of a task with a branch per story is never
// squashed here: its commits stay private and the task is published as one
// commit.
func squashTask(ctx context.Context, dir, base string) (string, error) {
	invalid := func(format string, args ...any) error {
		return &deliveryError{"agent_delivery_invalid", fmt.Sprintf(format, args...)}
	}
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", base, "HEAD"); err != nil {
		return "", invalid("HEAD does not descend from the base of the task %s", base)
	}
	if merges, err := git(ctx, dir, "rev-list", "--merges", base+"..HEAD"); err != nil {
		return "", &deliveryError{"workspace", err.Error()}
	} else if merges != "" {
		return "", invalid("the task contains merge commits: %s", strings.ReplaceAll(merges, "\n", ", "))
	}
	list, err := git(ctx, dir, "rev-list", "--reverse", base+"..HEAD")
	if err != nil {
		return "", &deliveryError{"workspace", err.Error()}
	}
	commits := strings.Fields(list)
	switch len(commits) {
	case 0:
		return "", invalid("the task has no commit on top of %s", base)
	case 1:
		return commits[0], nil
	}
	if _, err := git(ctx, dir, "reset", "--soft", base); err != nil {
		return "", &deliveryError{"workspace", err.Error()}
	}
	if _, err := git(ctx, dir, "commit", "--quiet", "--no-verify", "--allow-empty", "--reuse-message="+commits[0]); err != nil {
		// Put the commits back: the delivery is still there to inspect.
		_, _ = git(ctx, dir, "reset", "--soft", commits[len(commits)-1])
		return "", &deliveryError{"workspace", "squashing the task: " + err.Error()}
	}
	return headCommit(ctx, dir)
}

// writeTaskPrompt is the specification part of the prompt of a task: the
// story (title and goal, never the whole plan), the current task and the
// summaries of the tasks already done. ownBranch is
// a task on a branch of its own, published as one commit on the branch of
// the story; otherwise the commits of the task are squashed on the branch of
// the task.
func writeTaskPrompt(b *strings.Builder, spec *contracts.AgentSpec, ownBranch bool) {
	u := spec.Task
	if s := strings.TrimSpace(spec.Spec); s != "" {
		b.WriteString("## The story\n\n")
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(b, "## Current task %d/%d: %s\n\n", u.Index, u.Total, u.Title)
	if s := strings.TrimSpace(u.Spec); s != "" {
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	if len(spec.PreviousTasks) > 0 {
		if ownBranch {
			b.WriteString("## Tasks already done\n\nThey are already published on the branch of the story, where the branch of this task starts; build on them.\n\n")
		} else {
			b.WriteString("## Tasks already done\n\nThey are already committed on this branch; build on them.\n\n")
		}
		for i, p := range spec.PreviousTasks {
			fmt.Fprintf(b, "%d. %s", i+1, p.Title)
			if p.Commit != "" {
				fmt.Fprintf(b, " (%s)", short(p.Commit))
			}
			if p.Summary != "" {
				b.WriteString(" — " + p.Summary)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("Implement ONLY this task: do not start later tasks of the plan. Leave the tree building and the tests green. ")
	if ownBranch {
		b.WriteString("Commit on the branch of the task as often as you need: the platform publishes the task as one commit on the branch of the story; never merge.\n\n")
	} else {
		b.WriteString("Deliver it as one commit (the platform squashes several commits of the task into one); never merge.\n\n")
	}
}

// claudeFeatures reads the enforcement capabilities from `claude --help`:
// the cost cap and the tool ban need their flag; the effort also goes
// through --settings, so it only needs one of the two.
func claudeFeatures(help string) []string {
	var out []string
	if strings.Contains(help, "--max-budget-usd") {
		out = append(out, contracts.CapabilityBudgetCap)
	}
	if strings.Contains(help, "--disallowedTools") || strings.Contains(help, "--disallowed-tools") {
		out = append(out, contracts.CapabilityDisallowTools)
	}
	if strings.Contains(help, "--effort") || strings.Contains(help, "--settings") {
		out = append(out, contracts.CapabilityEffort)
	}
	return out
}

// ProbeClaudeFeatures runs `claude --help` and returns the enforcement
// capabilities the installed CLI offers; nil when it cannot be read.
func ProbeClaudeFeatures(ctx context.Context, bin string) []string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--help").CombinedOutput()
	if err != nil {
		return nil
	}
	return claudeFeatures(string(out))
}

// disallowedToolsFlag is the spelling of the flag that bans tools in the
// installed CLI, empty when it has none.
func disallowedToolsFlag(help string) string {
	switch {
	case strings.Contains(help, "--disallowedTools"):
		return "--disallowedTools"
	case strings.Contains(help, "--disallowed-tools"):
		return "--disallowed-tools"
	}
	return ""
}

// checkEnforcement refuses what the CLI cannot impose: a control that is set
// but has no flag in the installed CLI must not be silently skipped.
func checkEnforcement(help string, enf *contracts.AgentEnforcement) error {
	if enf == nil {
		return nil
	}
	var missing []string
	if enf.MaxBudgetUSD > 0 && !strings.Contains(help, "--max-budget-usd") {
		missing = append(missing, contracts.CapabilityBudgetCap)
	}
	if len(enf.DisallowedTools) > 0 && disallowedToolsFlag(help) == "" {
		missing = append(missing, contracts.CapabilityDisallowTools)
	}
	if len(missing) > 0 {
		return &deliveryError{"capability_missing", "the installed CLI cannot impose " + strings.Join(missing, ", ") + ", which the selection of the task requires"}
	}
	return nil
}

// enforcementArgs are the flags that impose the cost cap and the tool ban.
// The tool ban is variadic: it goes last, so that it does not swallow other
// arguments.
func enforcementArgs(help string, enf *contracts.AgentEnforcement) (budget, tools []string) {
	if enf == nil {
		return nil, nil
	}
	if enf.MaxBudgetUSD > 0 {
		budget = []string{"--max-budget-usd", strconv.FormatFloat(enf.MaxBudgetUSD, 'f', -1, 64)}
	}
	if len(enf.DisallowedTools) > 0 {
		tools = []string{disallowedToolsFlag(help), strings.Join(enf.DisallowedTools, ",")}
	}
	return budget, tools
}
