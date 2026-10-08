package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dor/internal/runner"
	"dor/internal/watch"
	"dor/pkg/client"
)

const usage = `usage:
  runner worker --server URL --id RUNNER_ID [--workdir DIR] [--claude-bin PATH]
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
	serverURL := fs.String("server", "http://localhost:8080", "control plane URL")
	runnerID := fs.String("id", "", "unique runner identifier")
	workdir := fs.String("workdir", defaultWorkdir(), "directory for worktrees, logs and the viewer socket")
	claudeBin := fs.String("claude-bin", "claude", "Claude Code executable")
	claudeArgs := fs.String("claude-args", "--dangerously-skip-permissions", "extra arguments for Claude Code, space separated")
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
	w := runner.NewWorker(runner.Config{
		RunnerID:   *runnerID,
		Workdir:    abs,
		ClaudeBin:  *claudeBin,
		ClaudeArgs: strings.Fields(*claudeArgs),
		SocketPath: runner.DefaultSocketPath(abs),
	}, api, logger)
	logger.Info("worker started", "runner_id", *runnerID, "server", *serverURL, "workdir", abs, "viewer_socket", runner.DefaultSocketPath(abs))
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
