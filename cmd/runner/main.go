package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"dor/internal/runner"
	"dor/internal/watch"
	"dor/pkg/client"
)

const usage = `usage:
  runner worker --server URL --id RUNNER_ID [--workdir DIR] [--claude-bin PATH] [--codex-bin PATH] [--token TOKEN]
  runner watch [--workdir DIR | --socket PATH]`

func main() {
	args := os.Args[1:]
	cmd := "worker"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch cmd {
	case "worker":
		err = runWorker(ctx, args)
	case "watch":
		err = runWatch(ctx, args)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "runner:", err)
		os.Exit(1)
	}
}

func defaultWorkdir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".forgearr/runner"
	}
	return filepath.Join(home, ".forgearr", "runner")
}

func runWorker(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	serverURL := fs.String("server", envOr("CLIENT_API_URL", "http://localhost:8080"), "control plane URL (env CLIENT_API_URL)")
	runnerID := fs.String("id", "", "unique runner identifier")
	workdir := fs.String("workdir", defaultWorkdir(), "directory for worktrees, logs and the viewer socket")
	claudeBin := fs.String("claude-bin", findCLI("claude", "anthropic.claude-code-*/resources/native-binary/claude"), "Claude Code executable")
	claudeArgs := fs.String("claude-args", "--dangerously-skip-permissions", "extra arguments for Claude Code in development runs, space separated")
	planClaudeArgs := fs.String("plan-claude-args", "", "extra arguments for Claude Code in planner runs (plan mode), space separated")
	codexBin := fs.String("codex-bin", findCLI("codex", "openai.chatgpt-*/bin/linux-x86_64/codex"), "Codex executable for adversarial reviews (empty disables them)")
	codexArgs := fs.String("codex-args", "--sandbox read-only", "sandbox arguments for codex exec, space separated")
	token := fs.String("token", os.Getenv("FORGE_RUNNER_TOKEN"), "bearer token of the runner API (env FORGE_RUNNER_TOKEN)")
	_ = fs.Parse(args)

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if *runnerID == "" {
		return fmt.Errorf("runner ID is required (--id)")
	}
	abs, err := filepath.Abs(*workdir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	api, err := client.NewRunner(*serverURL, &http.Client{Timeout: 35 * time.Second})
	if err != nil {
		return err
	}
	api.WithToken(*token)
	w := runner.NewWorker(runner.Config{
		RunnerID:       *runnerID,
		Workdir:        abs,
		ClaudeBin:      *claudeBin,
		ClaudeArgs:     strings.Fields(*claudeArgs),
		PlanClaudeArgs: strings.Fields(*planClaudeArgs),
		CodexBin:       *codexBin,
		CodexArgs:      strings.Fields(*codexArgs),
		SocketPath:     runner.DefaultSocketPath(abs),
	}, api, logger)
	logger.Info("worker started", "runner_id", *runnerID, "server", *serverURL, "workdir", abs, "viewer_socket", runner.DefaultSocketPath(abs), "capabilities", w.Capabilities())
	return w.Run(ctx)
}

func runWatch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	workdir := fs.String("workdir", defaultWorkdir(), "runner workdir")
	socket := fs.String("socket", "", "viewer socket (default: WORKDIR/runner.sock)")
	_ = fs.Parse(args)
	path := *socket
	if path == "" {
		path = runner.DefaultSocketPath(*workdir)
	}
	return watch.Run(ctx, path)
}

// findCLI returns name if it is in PATH, otherwise the newest binary bundled
// with a VS Code extension matching pattern, otherwise name.
func findCLI(name, pattern string) string {
	if _, err := exec.LookPath(name); err == nil {
		return name
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return name
	}
	matches, _ := filepath.Glob(filepath.Join(home, ".vscode-server", "extensions", pattern))
	if len(matches) == 0 {
		return name
	}
	sort.Strings(matches)
	return matches[len(matches)-1]
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
