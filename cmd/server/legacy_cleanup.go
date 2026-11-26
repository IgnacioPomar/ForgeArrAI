package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dor/internal/circuit"
	"dor/internal/legacycleanup"
	"dor/internal/planning"
	"dor/internal/registry"
	"dor/internal/store"
	"dor/internal/work"
	"dor/internal/workflows"
)

// legacyCleanup is the subcommand `server legacy-history-cleanup`: it retires
// the operational history that predates the records of the steps of a task
// (see package legacycleanup). Run by hand with the server stopped, after a
// backup of the database. It never migrates: the new storage must exist already
// (the server applies its migrations), and a dry run writes nothing. It
// returns the exit code.
func legacyCleanup(args []string) int {
	fs := flag.NewFlagSet("legacy-history-cleanup", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "only count what would change; nothing is written")
	dbURL := fs.String("database-url", os.Getenv("DATABASE_URL"), "PostgreSQL URL (env DATABASE_URL)")
	dbSchema := fs.String("db-schema", envOr("FORGEARRAI_DB_SCHEMA", store.DefaultSchema), "PostgreSQL schema of the project (env FORGEARRAI_DB_SCHEMA)")
	resolverModel := fs.String("conflict-resolver-model", "", "same as the server's, so that the tasks load as it loads them")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dbURL == "" {
		fmt.Fprintln(os.Stderr, "legacy-history-cleanup: DATABASE_URL (or --database-url) is required")
		return 2
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := store.Open(ctx, *dbURL, *dbSchema)
	if err != nil {
		logger.Error("database", "error", err)
		return 1
	}
	defer pool.Close()
	// The checks read the stories as the server does, from tasks restored
	// from the database at that moment (restoring queues nothing).
	reader := func(ctx context.Context) (legacycleanup.Reader, error) {
		queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
		tasks := circuit.New(queue, time.Now)
		tasks.SetConflictResolver(*registry.ConflictResolver.Pin(*resolverModel, nil))
		if err := tasks.Restore(ctx, store.NewExecutionStore(pool)); err != nil {
			return nil, fmt.Errorf("restore tasks: %w", err)
		}
		plans := planning.New(pool, queue, planning.DefaultConfig(), time.Now, logger)
		plans.SetExecutions(tasks)
		plans.SetFlows(workflows.New(pool, nil, time.Now, logger))
		return plans, nil
	}

	if !*dryRun {
		fmt.Fprintln(os.Stderr, "legacy-history-cleanup: deleting; the server must be stopped and the database backed up (--dry-run counts only)")
	}
	counts, err := legacycleanup.New(pool, reader, time.Now, logger).Run(ctx, legacycleanup.Options{DryRun: *dryRun})
	fmt.Print(counts.Format(*dryRun))
	if err != nil {
		logger.Error("legacy-history-cleanup", "error", err)
		return 1
	}
	return 0
}
