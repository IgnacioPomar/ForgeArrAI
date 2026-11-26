package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"dor/pkg/contracts"
)

const (
	defaultToolTimeout = 30 * time.Minute
	// defaultToolOutputLimit caps the test output published per step.
	defaultToolOutputLimit = 2 << 20
)

// runTool runs a tool action in the task worktree and normalizes its result.
// Test failures are results; only problems running the command are
// execution errors. The output goes to the tools panel, to the local logs and,
// up to the configured limit, to the transcript through sink.
func (w *Worker) runTool(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) contracts.ToolOutput {
	spec := action.Tool
	out := contracts.ToolOutput{Command: spec.Command, TargetCommit: spec.TargetCommit, StartedAt: time.Now(), ExitCode: -1}
	execErr := func(classification, msg string) contracts.ToolOutput {
		out.Outcome = contracts.OutcomeExecutionError
		out.Classification = classification
		out.Diagnostic = msg
		out.EndedAt = time.Now()
		w.hub.Line(PanelTools, "✖ "+classification+": "+msg)
		return out
	}

	tw, err := prepareExecutionWorkspace(ctx, w.cfg.Workdir, w.cfg.RepoRoot, action.ExecutionID, action.Workspace)
	if err != nil {
		var dErr *deliveryError
		if errors.As(err, &dErr) {
			return execErr(dErr.kind, dErr.msg)
		}
		return execErr("workspace", err.Error())
	}
	dir := tw.dir
	out.StoryBranch, out.TaskBranch = tw.storyBranch, tw.taskBranch
	// Verify that the workspace is exactly the delivered commit.
	head, err := headCommit(ctx, dir)
	if err != nil {
		return execErr("workspace", err.Error())
	}
	if spec.TargetCommit == "" {
		out.TargetCommit = head
	} else if !sameCommit(head, spec.TargetCommit) {
		return execErr("workspace", fmt.Sprintf("worktree HEAD %s is not the target commit %s", head, spec.TargetCommit))
	}
	out.TargetCommit = head
	if dirty, err := dirtyFiles(ctx, dir); err != nil || dirty != "" {
		return execErr("workspace", "worktree has uncommitted changes:\n"+dirty)
	}
	// The tree tested: its evidence is reused on a commit with the same one.
	if out.TargetTree, err = treeOf(ctx, dir, head); err != nil {
		return execErr("workspace", err.Error())
	}

	timeout := defaultToolTimeout
	if spec.TimeoutSeconds > 0 {
		timeout = time.Duration(spec.TimeoutSeconds) * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	logBase := filepath.Join(w.cfg.Workdir, "logs", action.ID+fmt.Sprintf("-a%d", action.Attempt))
	if err := os.MkdirAll(filepath.Dir(logBase), 0o755); err != nil {
		return execErr("start_failed", err.Error())
	}
	stdoutFile, err := os.Create(logBase + ".stdout")
	if err != nil {
		return execErr("start_failed", err.Error())
	}
	defer stdoutFile.Close()
	stderrFile, err := os.Create(logBase + ".stderr")
	if err != nil {
		return execErr("start_failed", err.Error())
	}
	defer stderrFile.Close()
	out.LogsRef = logBase + ".{stdout,stderr}"

	var transform func(string) (string, bool)
	if spec.Evaluator == contracts.EvaluatorGoTestJSON {
		transform = goTestDisplay
	}
	publish := toolPublisher(sink, w.cfg.ToolOutputLimit)
	stdoutW := &lineWriter{hub: w.hub, panel: PanelTools, file: stdoutFile, transform: transform, observe: publish(streamToolStdout)}
	stderrW := &lineWriter{hub: w.hub, panel: PanelTools, file: stderrFile, observe: publish(streamToolStderr)}

	w.hub.Line(PanelTools, "")
	w.hub.Line(PanelTools, fmt.Sprintf("━━ %s · ronda %d · commit %s", action.StepID, action.Round, short(head)))
	w.hub.Line(PanelTools, "$ "+strings.Join(spec.Command, " "))
	runnerEvent(sink, map[string]any{"invocation": action.StepID + "-" + fmt.Sprint(action.Round), "command": strings.Join(spec.Command, " "), "dir": spec.Dir, "target_commit": head})

	cmd := exec.CommandContext(runCtx, spec.Command[0], spec.Command[1:]...)
	cmd.Dir = filepath.Join(dir, spec.Dir)
	cmd.Stdout, cmd.Stderr = stdoutW, stderrW
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second

	if err := cmd.Start(); err != nil {
		return execErr("start_failed", err.Error())
	}
	waitErr := cmd.Wait()
	stdoutW.Flush()
	stderrW.Flush()
	out.EndedAt = time.Now()
	var guardErr error
	if tw.guard != nil {
		// A tool runs whatever its command does: it must not have touched
		// other refs either.
		guardErr = tw.guard.check()
	}

	// A tool that commits leaves the tree as it found it unless it succeeds.
	discard := func() {
		if spec.Commit {
			out.TreeChanged, out.Discarded = discardAltered(dir, action.ExecutionID, head)
		}
	}
	if guardErr != nil {
		discard()
		return execErr("refs_moved", guardErr.Error())
	}
	switch {
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		discard()
		return execErr("timeout", fmt.Sprintf("command exceeded %s", timeout))
	case ctx.Err() != nil:
		discard()
		return execErr("cancelled", "runner stopped or lease lost")
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		discard()
		return execErr("start_failed", waitErr.Error())
	}
	out.ExitCode = cmd.ProcessState.ExitCode()

	stdout, _ := os.ReadFile(logBase + ".stdout")
	stderr, _ := os.ReadFile(logBase + ".stderr")
	var ev evaluation
	if spec.Evaluator == contracts.EvaluatorGoTestJSON {
		ev = evaluateGoTestJSON(out.ExitCode, string(stdout), string(stderr))
	} else {
		ev = evaluateExitCode(out.ExitCode, string(stdout), string(stderr))
	}
	out.Outcome, out.Classification, out.Diagnostic = ev.outcome, ev.classification, ev.diagnostic
	if spec.Commit {
		if out.Outcome == contracts.OutcomeTestsPassed {
			taskBase := spec.TaskBase
			if tw.task() {
				taskBase = "" // the task keeps its commits: it is published as one
			}
			commit, err := commitToolChanges(ctx, dir, action.StepID, spec.Command, taskBase)
			if err != nil {
				discard()
				return execErr("workspace", err.Error())
			}
			out.Commit = commit
		} else {
			discard()
		}
	}
	mark := "✔"
	if out.Outcome != contracts.OutcomeTestsPassed {
		mark = "✖"
	}
	w.hub.Line(PanelTools, fmt.Sprintf("%s %s %s (exit %d, %s)", mark, out.Outcome, out.Classification, out.ExitCode, out.EndedAt.Sub(out.StartedAt).Round(time.Millisecond)))
	return out
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

// toolPublisher returns, per stream, a function that publishes output lines
// to the transcript until limit bytes were sent between both streams; then
// it adds one "output truncated" runner line and drops the rest.
func toolPublisher(sink *eventSink, limit int) func(stream string) func(string) {
	var (
		mu        sync.Mutex
		sent      int
		truncated bool
	)
	return func(stream string) func(string) {
		return func(line string) {
			mu.Lock()
			sent += len(line) + 1
			over := sent > limit
			first := over && !truncated
			truncated = truncated || over
			mu.Unlock()
			switch {
			case first:
				runnerEvent(sink, map[string]any{"msg": "output truncated", "limit_bytes": limit})
			case !over:
				sink.Add(stream, line)
			}
		}
	}
}

// commitToolChanges commits what a modifying tool (a formatter, an autofix)
// changed in the worktree, on top of the commit it ran on, squashed into the
// commit of the task when it has a base. It returns the new commit, or ""
// when the command changed nothing.
func commitToolChanges(ctx context.Context, dir, stepID string, command []string, taskBase string) (string, error) {
	dirty, err := dirtyFiles(ctx, dir)
	if err != nil {
		return "", err
	}
	if dirty == "" {
		return "", nil
	}
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("chore(%s): %s", stepID, strings.Join(command, " "))
	if _, err := git(ctx, dir, "commit", "--quiet", "--no-verify", "-m", msg); err != nil {
		return "", err
	}
	if taskBase != "" {
		return squashTask(ctx, dir, taskBase)
	}
	return headCommit(ctx, dir)
}

// discardAltered puts the worktree back on commit, which was verified clean
// before the tool ran. What the tool left (changes, untracked files, commits)
// is first saved under refs/forge/abandoned/<task>/. It reports whether the
// tree was altered and whether it was discarded. It is best effort and
// independent of the action context, which may be the reason the tool
// stopped.
func discardAltered(dir, executionID, commit string) (changed, discarded bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	head, err := headCommit(ctx, dir)
	dirty, derr := dirtyFiles(ctx, dir)
	if err != nil || derr != nil {
		changed = true // unknown: it is not trusted
	} else {
		changed = dirty != "" || !sameCommit(head, commit)
	}
	if !changed {
		return false, false
	}
	if err == nil {
		saved := head
		if dirty != "" {
			if c, serr := saveAltered(ctx, dir, head); serr == nil {
				saved = c
			}
		}
		_, _ = git(ctx, dir, "update-ref", "refs/forge/abandoned/"+executionID+"/"+saved, saved)
	}
	_, e1 := git(ctx, dir, "reset", "--hard", "--quiet", commit)
	_, e2 := git(ctx, dir, "clean", "-fdq")
	return true, e1 == nil && e2 == nil
}

// saveAltered builds a commit with the dirty state of the tree on top of
// parent, through a temporary index: neither the index nor the branch move.
func saveAltered(ctx context.Context, dir, parent string) (string, error) {
	idx := filepath.Join(os.TempDir(), fmt.Sprintf("forge-index-%d", time.Now().UnixNano()))
	defer os.Remove(idx)
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+idx,
			"GIT_AUTHOR_NAME=forge", "GIT_AUTHOR_EMAIL=forge@localhost",
			"GIT_COMMITTER_NAME=forge", "GIT_COMMITTER_EMAIL=forge@localhost")
		b, err := cmd.Output()
		return strings.TrimSpace(string(b)), err
	}
	if _, err := run("read-tree", parent); err != nil {
		return "", err
	}
	if _, err := run("add", "-A"); err != nil {
		return "", err
	}
	tree, err := run("write-tree")
	if err != nil {
		return "", err
	}
	return run("commit-tree", tree, "-p", parent, "-m", "forge: tree left by a failed tool")
}
