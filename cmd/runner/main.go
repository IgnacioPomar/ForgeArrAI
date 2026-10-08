package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dor/pkg/client"
)

func main() {
	serverURL := flag.String("server", "http://localhost:8080", "control plane URL")
	runnerID := flag.String("id", "", "unique runner identifier")
	flag.Parse()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if *runnerID == "" {
		logger.Error("runner ID is required", "flag", "-id")
		os.Exit(2)
	}
	api, err := client.NewRunner(*serverURL, &http.Client{Timeout: 35 * time.Second})
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	for ctx.Err() == nil {
		action, err := api.NextAction(ctx, *runnerID)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			logger.Error("request failed", "error", err)
			os.Exit(1)
		}
		if action != nil {
			logger.Error("action execution is not implemented", "action_id", action.ID, "kind", action.Kind)
			os.Exit(1)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}
