package runner

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/client"
	"dor/pkg/contracts"
)

func TestWorkerKeepsPollingWhenVersionIsIncompatible(t *testing.T) {
	var polls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		polls.Add(1)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"` + contracts.CodeRunnerVersionIncompatible + `"}`))
	}))
	defer ts.Close()
	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)
	var logs bytes.Buffer // read only after Run has returned
	w := NewWorker(Config{ClaudeBin: "claude-not-installed", PollInterval: 10 * time.Millisecond}, api, slog.New(slog.NewTextHandler(&logs, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	// With the backoff of server errors, 20 polls would take minutes.
	assert.Eventually(t, func() bool { return polls.Load() >= 20 }, 5*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	assert.Equal(t, 1, strings.Count(logs.String(), "incompatible version"), logs.String())
	assert.NotContains(t, logs.String(), "next-action failed")
}
