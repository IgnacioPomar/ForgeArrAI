package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dor/internal/circuit"
	"dor/internal/server"
	"dor/internal/work"
)

func main() {
	addr := flag.String("listen", ":8080", "HTTP listen address")
	leaseTTL := flag.Duration("lease-ttl", 30*time.Second, "work item lease duration")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// In-memory state: tasks and results are lost on restart.
	queue := work.New(work.NewMemStore(), time.Now, *leaseTTL)
	tasks := circuit.New(queue, time.Now)
	handler := server.NewHandler(server.Deps{Queue: queue, Tasks: tasks, Logger: logger, NewRequestID: newRequestID})
	httpServer := &http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			logger.Error("server shutdown", "error", err)
		}
	}()

	logger.Info("server listening", "address", *addr)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}
}

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
