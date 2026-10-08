package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dor/pkg/contracts"
)

const defaultToolTimeout = 30 * time.Minute

// runTool runs a tool action in the task worktree and normalizes its result.
// Test failures are results; only problems running the command are
// execution errors.
func (w *Worker) runTool(ctx context.Context, action *contracts.RunnerAction) contracts.ToolOutput {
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

	dir, err := ensureWorktree(ctx, w.cfg.Workdir, action.TaskID, action.Workspace)
	if err != nil {
		return execErr("workspace", err.Error())
	}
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
	stdoutW := &lineWriter{hub: w.hub, panel: PanelTools, file: stdoutFile, transform: transform}
	stderrW := &lineWriter{hub: w.hub, panel: PanelTools, file: stderrFile}

	w.hub.Line(PanelTools, "")
	w.hub.Line(PanelTools, fmt.Sprintf("━━ %s · ronda %d · commit %s", action.StepID, action.Round, short(head)))
	w.hub.Line(PanelTools, "$ "+strings.Join(spec.Command, " "))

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

	switch {
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return execErr("timeout", fmt.Sprintf("command exceeded %s", timeout))
	case ctx.Err() != nil:
		return execErr("cancelled", "runner stopped or lease lost")
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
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
