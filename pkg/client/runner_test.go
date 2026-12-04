package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"dor/pkg/contracts"
)

// TestRequestsCarryRunnerHeaders calls every runner endpoint and checks that
// each request that reached the server carries both headers. Responses are
// ignored (the server answers 204): only the requests are under test.
func TestRequestsCarryRunnerHeaders(t *testing.T) {
	tests := []struct {
		name       string
		version    string
		autoUpdate bool
		wantVer    string
		wantUpdate string
	}{
		{"default", "", false, "dev", contracts.RunnerUpdateOff},
		{"versioned without autoupdate", "1.0.20261203+0a1b2c3d", false, "1.0.20261203+0a1b2c3d", contracts.RunnerUpdateOff},
		{"versioned with autoupdate", "1.0.20261203+0a1b2c3d", true, "1.0.20261203+0a1b2c3d", contracts.RunnerUpdateAuto},
	}
	calls := map[string]func(c *Runner, ctx context.Context){
		"next-action": func(c *Runner, ctx context.Context) { _, _ = c.NextAction(ctx, "queue-1") },
		"heartbeat":   func(c *Runner, ctx context.Context) { _, _ = c.Heartbeat(ctx, contracts.HeartbeatRequest{}) },
		"result":      func(c *Runner, ctx context.Context) { _, _ = c.Result(ctx, contracts.ResultRequest{}) },
		"failure":     func(c *Runner, ctx context.Context) { _ = c.Failure(ctx, contracts.FailureRequest{}) },
		"version":     func(c *Runner, ctx context.Context) { _, _ = c.Version(ctx) },
		"download": func(c *Runner, ctx context.Context) {
			_, _ = c.DownloadRunner(ctx, "/runner/v1/runner-binary/linux/amd64", io.Discard)
		},
		"events":     func(c *Runner, ctx context.Context) { _ = c.Events(ctx, contracts.EventsRequest{}) },
		"register":   func(c *Runner, ctx context.Context) { _, _ = c.Register(ctx, contracts.RegisterRunnerRequest{}) },
		"presence":   func(c *Runner, ctx context.Context) { _, _ = c.Presence(ctx, "r1", contracts.RunnerPresenceRequest{}) },
		"deregister": func(c *Runner, ctx context.Context) { _ = c.Deregister(ctx, "r1") },
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen []http.Header
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.Header.Clone())
				paths = append(paths, r.Method+" "+r.URL.Path)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			c, err := NewRunner(srv.URL, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			c.WithVersion(tt.version, tt.autoUpdate)
			for name, call := range calls {
				call(c, context.Background())
				_ = name
			}
			if len(seen) != len(calls) {
				t.Fatalf("server saw %d requests, want %d: %v", len(seen), len(calls), paths)
			}
			for i, h := range seen {
				if v := h.Get(contracts.HeaderRunnerVersion); v != tt.wantVer {
					t.Errorf("%s: %s = %q, want %q", paths[i], contracts.HeaderRunnerVersion, v, tt.wantVer)
				}
				if u := h.Get(contracts.HeaderRunnerUpdate); u != tt.wantUpdate {
					t.Errorf("%s: %s = %q, want %q", paths[i], contracts.HeaderRunnerUpdate, u, tt.wantUpdate)
				}
			}
		})
	}
}
