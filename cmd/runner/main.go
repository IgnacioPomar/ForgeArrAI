package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dor/internal/identity"
	"dor/internal/runner"
	"dor/internal/selfupdate"
	buildversion "dor/internal/version"
	"dor/internal/watch"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

const usage = `usage:
  runner version | --version                  print the runner version
  runner worker --server URL [--id QUEUE_ID] [--instance UUID] [--role NAME] [--require-project=false] [--workdir DIR] [--claude-bin PATH] [--codex-bin PATH] [--token TOKEN]
                [--progress events|heartbeat|quiet] [--progress-interval 30s] [--tool-output-limit BYTES]
                [--self-update=false] [--install-dir DIR]
  runner watch [--workdir DIR | --socket PATH]
  runner whoami [--dir DIR] [--json]          identity of this devcontainer, working copy and its runners
  runner instances [--dir DIR] [--json]       instances of the working copy and their locks
  runner attach PROJECT_ID [--instance UUID] [--role ROLE] [--server URL] [--api-token TOKEN]
                                              absorb the runner into a notebook, adding its remote as a repository (default role: source)
  runner devcontainer-id                      print (creating it if needed) the devcontainer UUID;
                                              run it as root in the installer to create /etc/forgearrai/devcontainer.uuid`

// version is set at build time (-ldflags "-X main.version=…").
var version = "dev"

// commandFor picks the subcommand from the arguments (without the program name)
// and returns the arguments left for it. "--version" is the version command; a
// first argument that starts with "-" (or no argument) means the default worker.
func commandFor(args []string) (cmd string, rest []string) {
	switch {
	case len(args) > 0 && args[0] == "--version":
		return "version", args[1:]
	case len(args) > 0 && !strings.HasPrefix(args[0], "-"):
		return args[0], args[1:]
	default:
		return "worker", args
	}
}

func main() {
	cmd, args := commandFor(os.Args[1:])
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch cmd {
	case "version":
		err = printVersion(os.Stdout)
	case "worker":
		err = runWorker(ctx, args)
	case "watch":
		err = runWatch(ctx, args)
	case "whoami":
		err = runWhoami(ctx, args)
	case "instances":
		err = runInstances(args)
	case "attach":
		err = runAttach(ctx, args)
	case "devcontainer-id":
		err = runDevcontainerID()
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "runner:", err)
		os.Exit(1)
	}
}

// printVersion writes the version the binary was built with, one line.
func printVersion(out io.Writer) error {
	_, err := fmt.Fprintln(out, version)
	return err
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
	runnerID := fs.String("id", "", "runner identifier in the work queue (default: the instance id, stable across restarts)")
	instanceID := fs.String("instance", os.Getenv(identity.EnvInstanceID), "instance to run as (env FORGEARRAI_INSTANCE_ID; default: the oldest free instance of the working copy, or a new one)")
	role := fs.String("role", "", "function of the instance (planner, reviewer…), stored with it")
	requireProject := fs.Bool("require-project", true, "take work only once the server assigned the runner to a project")
	workdir := fs.String("workdir", defaultWorkdir(), "directory for worktrees, logs and the viewer socket")
	claudeBin := fs.String("claude-bin", "", "Claude Code executable (empty: autodetect in PATH and editor extensions)")
	claudeArgs := fs.String("claude-args", "--dangerously-skip-permissions", "extra arguments for Claude Code in development runs, space separated")
	planClaudeArgs := fs.String("plan-claude-args", "", "extra arguments for Claude Code in planner runs (plan mode), space separated")
	codexBin := fs.String("codex-bin", "", "Codex executable for adversarial reviews (empty: autodetect in PATH and editor extensions)")
	claudeModels := fs.String("claude-models", strings.Join(defaultClaudeModels, ","), "models offered through Claude Code, comma separated (the CLI cannot list them)")
	codexModels := fs.String("codex-models", "", "models offered through Codex, comma separated (empty: the CLI default)")
	codexArgs := fs.String("codex-args", "--sandbox read-only", "sandbox arguments for codex exec, space separated")
	token := fs.String("token", os.Getenv("FORGE_RUNNER_TOKEN"), "bearer token of the runner API (env FORGE_RUNNER_TOKEN)")
	progress := fs.String("progress", runner.ProgressEvents, "console progress of each action: events (summarized events and heartbeat), heartbeat (only the heartbeat) or quiet (only start and end)")
	progressInterval := fs.Duration("progress-interval", runner.DefaultProgressInterval, "silence after which the console logs a \"still running\" heartbeat")
	toolOutputLimit := fs.Int("tool-output-limit", 2<<20, "bytes of test output published to the transcript per step (the local logs keep all of it)")
	selfUpdateDefault, err := envBool(envSelfUpdate, true)
	if err != nil {
		return err
	}
	selfUpdate := fs.Bool("self-update", selfUpdateDefault, "keep the runner on the version of the server: download it and relaunch (env FORGEARRAI_RUNNER_SELF_UPDATE)")
	installDir := fs.String("install-dir", os.Getenv(envInstallDir), "home with the releases/ and current layout that self-update works on (env FORGEARRAI_RUNNER_HOME; default: the home of this executable)")
	_ = fs.Parse(args)
	if !runner.ValidProgressMode(*progress) {
		return fmt.Errorf("invalid --progress %q: use events, heartbeat or quiet", *progress)
	}
	if *progressInterval <= 0 {
		return fmt.Errorf("invalid --progress-interval %s: it must be positive", *progressInterval)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	*claudeBin = detectCLI(logger, "claude", *claudeBin, "resources/native-binary/claude", "anthropic.claude-code-*", "no planning (plan:claude) and no development runs")
	*codexBin = detectCLI(logger, "codex", *codexBin, "bin/linux-x86_64/codex", "openai.chatgpt-*", "no adversarial reviews (review:codex)")
	id, err := identity.Resolve(ctx, identity.Options{InstanceID: *instanceID, Role: *role, Version: version})
	if err != nil {
		return fmt.Errorf("runner identity: %w", err)
	}
	defer id.Close()
	// The variable names the instance of this process only: agents and tools
	// inherit the environment and must not ask for an instance that is locked.
	// relaunch sets it again for the new runner.
	if err := os.Unsetenv(identity.EnvInstanceID); err != nil {
		return err
	}
	if *runnerID == "" {
		*runnerID = id.Instance.InstanceID
	}
	logIdentity(logger, id)
	abs, err := filepath.Abs(*workdir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	agents := detectAgents(ctx, logger, map[string]agentSpec{
		"claude": {bin: *claudeBin, models: splitList(*claudeModels)},
		"codex":  {bin: *codexBin, models: splitList(*codexModels)},
	})
	api, err := client.NewRunner(*serverURL, &http.Client{Timeout: 35 * time.Second})
	if err != nil {
		return err
	}
	api.WithToken(*token)
	home := "" // install home self-update works on; empty: disabled
	if *selfUpdate {
		executable, err := os.Executable()
		if err != nil {
			logger.Warn("cannot locate the runner executable", "error", err)
		}
		home = selfUpdateHome(logger, version, *installDir, executable)
	}
	api.WithVersion(version, home != "")
	var updater *runner.Updater
	if home != "" {
		// Its own client: downloading a binary takes longer than an API call.
		downloads, err := client.NewRunner(*serverURL, &http.Client{Timeout: downloadTimeout})
		if err != nil {
			return err
		}
		downloads.WithToken(*token).WithVersion(version, true)
		updater = runner.NewUpdater(downloads, home, version, logger)
		logger.Info("self-update enabled", "version", version, "install_dir", home)
	}
	presence := runner.NewPresence(api, id, logger)
	presence.ServerURL = *serverURL
	presence.RequireProject = *requireProject
	w := runner.NewWorker(runner.Config{
		RunnerID:         *runnerID,
		Workdir:          abs,
		ClaudeBin:        *claudeBin,
		ClaudeArgs:       strings.Fields(*claudeArgs),
		PlanClaudeArgs:   strings.Fields(*planClaudeArgs),
		CodexBin:         *codexBin,
		CodexArgs:        strings.Fields(*codexArgs),
		Agents:           agents,
		SocketPath:       runner.DefaultSocketPath(abs),
		Ready:            presence.Ready,
		Progress:         *progress,
		ProgressInterval: *progressInterval,
		ToolOutputLimit:  *toolOutputLimit,
		RepoRoot:         id.Git.Root,
		Updater:          updater,
	}, api, logger)
	presence.Activity = w.Activity
	if updater != nil {
		presence.UpdatePending = updater.Pending
	}
	if err := presence.Register(ctx); err != nil {
		logger.Warn("runner registration failed; retrying in the background", "error", err)
	}
	pctx, stopPresence := context.WithCancel(ctx)
	presenceDone := make(chan struct{})
	go func() {
		defer close(presenceDone)
		presence.Run(pctx)
	}()
	// leave stops the heartbeats before deregistering, so that none of them
	// registers the runner again.
	leave := sync.OnceFunc(func() {
		stopPresence()
		<-presenceDone
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		presence.Deregister(dctx)
	})
	defer leave()
	if updater == nil {
		go runner.LogVersionDifference(pctx, api, version, runner.DefaultVersionCheckInterval, logger)
	}
	logger.Info("worker started", "queue_id", *runnerID, "runner_id", id.RunnerID, "server", *serverURL, "workdir", abs, "viewer_socket", runner.DefaultSocketPath(abs), "capabilities", w.Capabilities())
	if err := w.Run(ctx); !errors.Is(err, runner.ErrRestartForUpdate) {
		return err
	}
	leave()
	if ctx.Err() != nil {
		return nil // asked to stop meanwhile
	}
	instance := id.Instance.InstanceID
	// The relaunched runner takes the lock of the same instance.
	if err := id.Close(); err != nil {
		logger.Warn("cannot release the instance", "error", err)
	}
	return relaunch(home, os.Args, os.Environ(), instance)
}

const (
	envSelfUpdate = "FORGEARRAI_RUNNER_SELF_UPDATE"
	envInstallDir = "FORGEARRAI_RUNNER_HOME"

	downloadTimeout = 15 * time.Minute
)

// selfUpdateHome returns the home self-update works on: installDir, or else the
// one executable is installed in. It returns "", with a warning, when the runner
// cannot update itself: a build without version, or no layout.
func selfUpdateHome(log *slog.Logger, own, installDir, executable string) string {
	if !buildversion.Versioned(own) {
		log.Warn("self-update disabled: this runner was built without a version", "version", own)
		return ""
	}
	if installDir == "" {
		home, ok := selfupdate.DetectHome(executable)
		if !ok {
			log.Warn("self-update disabled: the runner is not installed as <home>/releases/<version>/runner with a <home>/current link", "executable", executable)
		}
		return home
	}
	home := absPath(installDir)
	if !selfupdate.IsHome(home) {
		log.Warn("self-update disabled: the install directory has no current link", "install_dir", home)
		return ""
	}
	return home
}

// execFunc replaces the process; a variable so tests can observe the relaunch.
var execFunc = syscall.Exec

// relaunch replaces this process with the current runner of home, keeping the
// arguments, the working directory and the environment, in which it sets the
// instance to run as. It only returns on error.
func relaunch(home string, args, env []string, instanceID string) error {
	prefix := identity.EnvInstanceID + "="
	env = slices.DeleteFunc(slices.Clone(env), func(v string) bool { return strings.HasPrefix(v, prefix) })
	path := selfupdate.CurrentBinary(home)
	if err := execFunc(path, args, append(env, prefix+instanceID)); err != nil {
		return fmt.Errorf("relaunch %s: %w", path, err)
	}
	return nil
}

// envBool reads a boolean variable; unset or empty gives fallback.
func envBool(name string, fallback bool) (bool, error) {
	v := os.Getenv(name)
	if v == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s %q: use true or false", name, v)
	}
	return b, nil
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

// defaultClaudeModels mirrors the server's default planner models: Claude Code
// has no command to list what an account can use.
var defaultClaudeModels = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5-1", "claude-haiku-5-5"}

type agentSpec struct {
	bin    string
	models []string
}

// detectAgents asks every detected CLI for its version and logs one line per
// agent. CLIs that were not found are skipped.
func detectAgents(ctx context.Context, log *slog.Logger, specs map[string]agentSpec) []contracts.AgentInfo {
	var agents []contracts.AgentInfo
	for _, name := range []string{"claude", "codex"} {
		spec := specs[name]
		if spec.bin == "" {
			continue
		}
		version := cliVersion(ctx, spec.bin)
		if version == "" {
			log.Warn("cli version unknown", "name", name, "path", spec.bin)
		}
		info := contracts.AgentInfo{CLI: name, Version: version, Models: spec.models}
		if name == "claude" {
			info.Features = runner.ProbeClaudeFeatures(ctx, spec.bin)
			if len(info.Features) < 3 {
				log.Warn("claude lacks enforcement capabilities; units that need them will not be assigned to this runner", "features", info.Features)
			}
		}
		agents = append(agents, info)
		if name == "claude" && len(spec.models) == 0 {
			log.Warn("claude has no models: it cannot claim planner rounds (set --claude-models)")
		}
		models := spec.models
		if len(models) == 0 {
			models = []string{"(CLI default)"}
		}
		log.Info("agent detected", "name", name, "version", version, "models", models)
	}
	return agents
}

// cliVersion runs "<bin> --version" and returns the first line, or "".
func cliVersion(ctx context.Context, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
