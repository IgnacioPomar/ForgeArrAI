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
	claudeBin := fs.String("claude-bin", "", "Claude Code executable (empty: autodetect in PATH and editor extensions)")
	claudeArgs := fs.String("claude-args", "--dangerously-skip-permissions", "extra arguments for Claude Code in development runs, space separated")
	planClaudeArgs := fs.String("plan-claude-args", "", "extra arguments for Claude Code in planner runs (plan mode), space separated")
	codexBin := fs.String("codex-bin", "", "Codex executable for adversarial reviews (empty: autodetect in PATH and editor extensions)")
	codexArgs := fs.String("codex-args", "--sandbox read-only", "sandbox arguments for codex exec, space separated")
	token := fs.String("token", os.Getenv("FORGE_RUNNER_TOKEN"), "bearer token of the runner API (env FORGE_RUNNER_TOKEN)")
	_ = fs.Parse(args)

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	*claudeBin = detectCLI(logger, "claude", *claudeBin, "resources/native-binary/claude", "anthropic.claude-code-*", "no planning (plan:claude) and no development runs")
	*codexBin = detectCLI(logger, "codex", *codexBin, "bin/linux-x86_64/codex", "openai.chatgpt-*", "no adversarial reviews (review:codex)")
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

// extensionDirs are the editor-server folders whose extensions may bundle CLIs.
var extensionDirs = []string{".vscode-server", ".vscode-server-insiders", ".cursor-server"}

// detectCLI resolves a CLI to a path and logs the outcome; "" if not found.
func detectCLI(log *slog.Logger, name, explicit, extRel, extGlob, effect string) string {
	path, source := findCLI(name, explicit, extRel, extGlob)
	if path == "" {
		log.Warn("cli not found", "name", name, "effect", effect)
		return ""
	}
	log.Info("cli detected", "name", name, "path", path, "source", source)
	return path
}

// findCLI returns the executable path and where it came from ("flag", "PATH"
// or "extension"). An explicit value wins; otherwise PATH is searched, then
// the newest matching editor extension.
func findCLI(name, explicit, extRel, extGlob string) (path, source string) {
	if explicit != "" {
		if p, err := exec.LookPath(explicit); err == nil {
			return absPath(p), "flag"
		}
		return "", ""
	}
	if p, err := exec.LookPath(name); err == nil {
		return absPath(p), "PATH"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ""
	}
	var matches []string
	for _, dir := range extensionDirs {
		m, _ := filepath.Glob(filepath.Join(home, dir, "extensions", extGlob, extRel))
		matches = append(matches, m...)
	}
	if len(matches) == 0 {
		return "", ""
	}
	sort.Strings(matches)
	return matches[len(matches)-1], "extension"
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
