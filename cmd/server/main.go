package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/circuit"
	"dor/internal/planning"
	"dor/internal/policy"
	"dor/internal/registry"
	"dor/internal/server"
	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/work"
	"dor/internal/workflows"
)

// version is set at build time with -ldflags "-X main.version=<version>".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "legacy-history-cleanup" {
		os.Exit(legacyCleanup(os.Args[2:]))
	}
	def := planning.DefaultConfig()
	addr := flag.String("listen", ":"+envOr("SERVER_API_PORT", "8080"), "HTTP listen address (default :$SERVER_API_PORT)")
	leaseTTL := flag.Duration("lease-ttl", 30*time.Second, "work item lease duration")
	dbURL := flag.String("database-url", os.Getenv("DATABASE_URL"), "PostgreSQL URL (env DATABASE_URL); empty keeps the queue in memory and disables planning")
	dbSchema := flag.String("db-schema", envOr("FORGEARRAI_DB_SCHEMA", store.DefaultSchema), "PostgreSQL schema holding every table of the project; created if missing (env FORGEARRAI_DB_SCHEMA)")
	planModels := flag.String("plan-models", strings.Join(def.PlanModels, ","), "models allowed for the planner, comma separated; the first is the default")
	reviewModels := flag.String("review-models", "", "models allowed for the reviewer, comma separated; empty uses the Codex default")
	maxRounds := flag.Int("max-rounds", def.DefaultMaxRounds, "default round limit of a new idea")
	roundMode := flag.String("round-mode", def.DefaultRoundMode, "default round mode: resume or stateless")
	budget := flag.Float64("plan-budget-usd", def.MaxBudgetUSD, "maximum spend of one planner run (0: no limit)")
	planTimeout := flag.Duration("plan-timeout", def.PlanTimeout, "maximum duration of a planner run")
	reviewTimeout := flag.Duration("review-timeout", def.ReviewTimeout, "maximum duration of a review run")
	heartbeatGrace := flag.Duration("heartbeat-grace", def.HeartbeatGrace, "how long an implementation step may go without heartbeats after its lease expired before its run fails")
	apiToken := flag.String("api-token", os.Getenv("FORGE_API_TOKEN"), "bearer token required on /api/v1 (env FORGE_API_TOKEN)")
	readOnlyAPIToken := flag.String("api-read-token", os.Getenv("FORGE_API_READ_TOKEN"), "bearer token accepted on GET and HEAD of /api/v1 only (env FORGE_API_READ_TOKEN)")
	runnerToken := flag.String("runner-token", os.Getenv("FORGE_RUNNER_TOKEN"), "bearer token required on /runner/v1 (env FORGE_RUNNER_TOKEN)")
	runnerHeartbeat := flag.Duration("runner-heartbeat-interval", registry.DefaultConfig().HeartbeatInterval, "how often runners report they are alive; three missed heartbeats make a runner offline")
	resolverModel := flag.String("conflict-resolver-model", "", "model of the agent that resolves the conflicts of an integration (empty: "+registry.ConflictResolver.DefaultModel+", the default of its role)")
	reporterModel := flag.String("task-reporter-model", "", "model of the agent that writes the report of a Task with Subtasks (empty: "+registry.TaskReporter.DefaultModel+", the default of its role)")
	reporterBudget := flag.Float64("task-report-budget-usd", circuit.DefaultTaskReportBudgetUSD, "cost cap in USD of each call of the Task reporter")
	summaryBudget := flag.Int("summary-budget", circuit.DefaultSummaryBudget, "characters of the summaries of the work done that an agent gets in its prompt; the oldest are compacted past it")
	webDir := flag.String("web-dir", "web/dist", "built web UI to serve on /; ignored if missing")
	runnerDir := flag.String("runner-dir", envOr("FORGEARRAI_RUNNER_DIR", executableDir()), "directory holding the runner binary offered to runners, runner-linux-amd64 (env FORGEARRAI_RUNNER_DIR; default: the directory of the server executable)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if printVersionIfRequested(*showVersion, os.Stdout) {
		os.Exit(0)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	logger.Info("starting", "version", version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	deps := server.Deps{Logger: logger, NewRequestID: newRequestID, APIToken: *apiToken, ReadOnlyAPIToken: *readOnlyAPIToken, RunnerToken: *runnerToken, ServerVersion: version, RunnerDir: *runnerDir}
	var (
		queue   *work.Queue
		pool    *pgxpool.Pool
		plans   *planning.Service
		flowSvc *workflows.Service
	)
	if *dbURL == "" {
		logger.Warn("no DATABASE_URL: queue in memory, planning disabled; state is lost on restart")
		queue = work.New(work.NewMemStore(), time.Now, *leaseTTL)
	} else {
		var err error
		pool, err = store.Open(ctx, *dbURL, *dbSchema)
		if err != nil {
			logger.Error("database", "error", err)
			os.Exit(1)
		}
		defer pool.Close()
		if err := store.Migrate(ctx, pool); err != nil {
			logger.Error("migrations", "error", err)
			os.Exit(1)
		}
		queue = work.New(store.NewWorkStore(pool), time.Now, *leaseTTL)
		cfg := def
		cfg.PlanModels = splitList(*planModels)
		cfg.DefaultModel = ""
		if *reviewModels != "" {
			cfg.ReviewModels = splitList(*reviewModels)
			cfg.DefaultReviewModel = cfg.ReviewModels[0]
		}
		cfg.DefaultMaxRounds, cfg.DefaultRoundMode = *maxRounds, *roundMode
		cfg.MaxBudgetUSD, cfg.PlanTimeout, cfg.ReviewTimeout = *budget, *planTimeout, *reviewTimeout
		cfg.HeartbeatGrace = *heartbeatGrace
		cfg.ConflictResolverModel = *resolverModel
		cfg.TaskReporterModel, cfg.TaskReportBudgetUSD = *reporterModel, *reporterBudget
		cfg.AuthRequired = authRequired(*apiToken, *readOnlyAPIToken)
		plans = planning.New(pool, queue, cfg, time.Now, logger)
		deps.Planning = plans
		deps.Selection = plans
		deps.Spaces = space.New(pool, time.Now, logger)
		flowSvc = workflows.New(pool, nil, time.Now, logger)
		deps.Flows = flowSvc
		deps.Policy = policy.New(pool, cfg.PlanModels, time.Now, logger)
		deps.Calibration = policy.CalibrationService{Views: store.NewExecutionStore(pool).Views}
		deps.Registry = registry.New(pool, registry.Config{HeartbeatInterval: *runnerHeartbeat}, time.Now, logger)
	}
	deps.Queue = queue
	// Tasks created through the API name only the models of the planner.
	deps.ExecutionModels = splitList(*planModels)
	tasks := circuit.New(queue, time.Now)
	circuit.SetSummaryBudget(*summaryBudget)
	// Tasks created before their conflict resolver was fixed in them.
	tasks.SetConflictResolver(*registry.ConflictResolver.Pin(*resolverModel, nil))
	reporter := registry.TaskReporter.Pin(*reporterModel, nil)
	reporter.MaxBudgetUSD = *reporterBudget
	tasks.SetTaskReporter(*reporter)
	if pool != nil {
		if err := tasks.Restore(ctx, store.NewExecutionStore(pool)); err != nil {
			logger.Error("restore tasks", "error", err)
			os.Exit(1)
		}
	}
	if plans != nil {
		plans.SetExecutions(tasks)
		plans.SetFlows(flowSvc)
		tasks.SetBranchTaken(plans.StoryBranchTaken)
		tasks.SetStoryBranchRecorder(plans.RecordStoryBranch)
		tasks.SetTaskBranchRecorder(plans.RecordTaskBranch)
		tasks.SetPublications(plans)
		tasks.SetIntegrations(plans)
		// Once the tasks are restored and wired: the reconciliation also
		// completes the integrations a restart left pending.
		go reconcile(ctx, plans, logger)
	}
	deps.Executions = tasks
	if st, err := os.Stat(filepath.Join(*webDir, "index.html")); err == nil && !st.IsDir() {
		deps.Web = spa(*webDir)
		logger.Info("serving web UI", "dir", *webDir)
	}

	httpServer := &http.Server{Addr: *addr, Handler: server.NewHandler(deps), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			logger.Error("server shutdown", "error", err)
		}
	}()

	logger.Info("server listening", "address", *addr, "persistence", *dbURL != "", "schema", *dbSchema)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}
}

// reconcile applies transitions lost to a restart and fails runs whose
// lease expired with no attempts left, at startup and periodically.
func reconcile(ctx context.Context, plans *planning.Service, logger *slog.Logger) {
	for {
		if err := plans.Reconcile(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("reconcile", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

// spa serves the built UI; unknown paths get index.html (client routing).
func spa(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if st, err := os.Stat(path); err != nil || st.IsDir() {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(dir, "index.html"))
			return
		}
		files.ServeHTTP(w, r)
	})
}

// printVersionIfRequested writes the version to w when show is set and reports whether it did.
func printVersionIfRequested(show bool, w io.Writer) bool {
	if !show {
		return false
	}
	fmt.Fprintln(w, version)
	return true
}

// executableDir is the directory of the running executable, empty when it
// cannot be known.
func executableDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// authRequired reports whether the web UI must ask for a token: the API is
// protected when either the full or the read-only API token is configured.
func authRequired(apiToken, readOnlyAPIToken string) bool {
	return apiToken != "" || readOnlyAPIToken != ""
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		out = append(out, strings.TrimSpace(part))
	}
	return out
}

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
