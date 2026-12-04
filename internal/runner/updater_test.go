package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/version"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

const (
	runnerV1 = "1.0.20261201+11111111"
	runnerV2 = "1.0.20261202+22222222"
	runnerM2 = "2.0.20261203+33333333"
)

// updateServer serves the version, download and work endpoints, giving work by
// version like the real server.
type updateServer struct {
	mu      sync.Mutex
	version string
	corrupt bool // the binary does not match the announced checksum
	// refuse answers every next-action asking for an update, whatever the
	// versions; versionDown makes the version endpoint fail.
	refuse, versionDown bool
	actions             []*contracts.RunnerAction
	// log keeps "download", "next-action" and "result" in order of arrival.
	log []string
	// onDownload, if set, runs while a download is being served.
	onDownload func()
	url        string
}

func newUpdateServer(t *testing.T, serverVersion string) *updateServer {
	t.Helper()
	s := &updateServer{version: serverVersion}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func standInRunner(v string) string {
	return fmt.Sprintf("#!/bin/sh\n[ \"$1\" = version ] || exit 2\necho '%s'\n", v)
}

func (s *updateServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body := standInRunner(s.version)
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	switch r.URL.Path {
	case "/runner/v1/version":
		s.log = append(s.log, "version")
		if s.versionDown {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(contracts.ServerVersionResponse{Version: s.version, Runners: []contracts.RunnerBinary{
			{OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: sha, Size: int64(len(body)), Path: "/bin"},
		}})
	case "/bin":
		s.log = append(s.log, "download")
		if s.onDownload != nil {
			s.onDownload()
		}
		w.Header().Set(contracts.HeaderChecksumSHA256, sha)
		if s.corrupt {
			body = strings.Repeat("x", len(body))
		}
		_, _ = io.WriteString(w, body)
	case "/runner/v1/next-action":
		s.log = append(s.log, "next-action")
		err := version.Admit(s.version, r.Header.Get(contracts.HeaderRunnerVersion), r.Header.Get(contracts.HeaderRunnerUpdate) == contracts.RunnerUpdateAuto)
		if s.refuse {
			err = version.ErrUpdateRequired
		}
		if err != nil {
			code := contracts.CodeRunnerVersionIncompatible
			if err == version.ErrUpdateRequired {
				code = contracts.CodeRunnerUpdateRequired
			}
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(contracts.ErrorResponse{Code: code})
			return
		}
		if len(s.actions) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(s.actions[0])
		s.actions = s.actions[1:]
	case "/runner/v1/result":
		s.log = append(s.log, "result")
		_ = json.NewEncoder(w).Encode(contracts.ResultResponse{})
	case "/runner/v1/heartbeat":
		_ = json.NewEncoder(w).Encode(contracts.HeartbeatResponse{})
	case "/runner/v1/events":
		w.WriteHeader(http.StatusNoContent)
	default:
		s.log = append(s.log, r.URL.Path)
		http.NotFound(w, r)
	}
}

func (s *updateServer) set(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

func (s *updateServer) count(entry string) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.log {
		if e == entry {
			n++
		}
	}
	return n
}

// installedHome is a home with the layout, whose current release is v.
func installedHome(t *testing.T, v string) string {
	t.Helper()
	home := t.TempDir()
	release := filepath.Join(home, "releases", v)
	require.NoError(t, os.MkdirAll(release, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(release, "runner"), []byte(standInRunner(v)), 0o755))
	require.NoError(t, os.Symlink(filepath.Join("releases", v), filepath.Join(home, "current")))
	return home
}

func assertCurrent(t *testing.T, home, v string) {
	t.Helper()
	link, err := os.Readlink(filepath.Join(home, "current"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("releases", v), link)
}

type updatingWorker struct {
	*Worker
	updater *Updater
	home    string
	logs    *bytes.Buffer // read only after Run has returned
	cancel  context.CancelFunc
	done    chan error
}

// newUpdatingWorker prepares a worker of version own, installed with the
// layout, that updates itself from s. setup may change it before start.
func newUpdatingWorker(t *testing.T, s *updateServer, own string, setup ...func(*Config, *Updater)) *updatingWorker {
	t.Helper()
	api, err := client.NewRunner(s.url, &http.Client{Timeout: 30 * time.Second})
	require.NoError(t, err)
	api.WithVersion(own, true)
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	home := installedHome(t, own)
	u := NewUpdater(api, home, own, logger)
	u.CheckInterval, u.RetryDelay, u.MaxRetryDelay = time.Hour, 5*time.Millisecond, 20*time.Millisecond
	cfg := Config{RunnerID: "r1", Workdir: t.TempDir(), ClaudeBin: "claude-not-installed", PollInterval: 5 * time.Millisecond, Updater: u}
	for _, f := range setup {
		f(&cfg, u)
	}
	return &updatingWorker{Worker: NewWorker(cfg, api, logger), updater: u, home: home, logs: logs, done: make(chan error, 1)}
}

func (w *updatingWorker) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	t.Cleanup(cancel)
	go func() { w.done <- w.Run(ctx) }()
}

func (w *updatingWorker) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-w.done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the worker did not return")
		return nil
	}
}

func (w *updatingWorker) state() string {
	events, _, cancel := w.Hub().Subscribe()
	defer cancel()
	return events[len(events)-1].Status.State
}

func TestWorkerUpdatesBeforeAskingForWork(t *testing.T) {
	for name, tt := range map[string]struct{ own, server string }{
		"newer server":      {runnerV1, runnerV2},
		"rolled back":       {runnerV2, runnerV1},
		"another major":     {runnerV1, runnerM2},
		"rolled back major": {runnerM2, runnerV1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateServer(t, tt.server)
			w := newUpdatingWorker(t, s, tt.own)
			var during string
			s.onDownload = func() { during = w.state() }
			w.start(t)
			require.ErrorIs(t, w.wait(t), ErrRestartForUpdate)
			assertCurrent(t, w.home, tt.server)
			assert.Zero(t, s.count("next-action"))
			assert.Equal(t, 1, s.count("download"))
			assert.Equal(t, "actualizando", during)
		})
	}
}

// A server that changes between two checks refuses the next request, and the
// refusal makes the worker check at once.
func TestWorkerChecksWhenRefusedForItsVersion(t *testing.T) {
	for name, target := range map[string]string{"update required": runnerV2, "incompatible": runnerM2} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateServer(t, runnerV1)
			w := newUpdatingWorker(t, s, runnerV1) // checks every hour
			w.start(t)
			require.Eventually(t, func() bool { return s.count("next-action") > 0 }, 5*time.Second, time.Millisecond)
			s.set(func() { s.version = target })
			require.ErrorIs(t, w.wait(t), ErrRestartForUpdate)
			assertCurrent(t, w.home, target)
			assert.Equal(t, 3, s.count("version"), "the check at start, the one on the refusal and the one of the download")
		})
	}
}

func TestWorkerWithTheServerVersionNeverUpdates(t *testing.T) {
	for name, server := range map[string]string{"same version": runnerV1, "dev server": "dev"} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateServer(t, server)
			w := newUpdatingWorker(t, s, runnerV1, func(_ *Config, u *Updater) { u.CheckInterval = 5 * time.Millisecond })
			w.start(t)
			require.Eventually(t, func() bool { return s.count("version") >= 5 && s.count("next-action") >= 5 }, 5*time.Second, time.Millisecond)
			w.cancel()
			require.NoError(t, w.wait(t))
			assert.Zero(t, s.count("download"))
			assert.False(t, w.updater.Pending())
			assertCurrent(t, w.home, runnerV1)
		})
	}
}

func TestWorkerFinishesTheActionBeforeUpdating(t *testing.T) {
	r := newRunnerRepo(t)
	_, head := deliver(t, r, "T-1", "one.txt")
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	s := newUpdateServer(t, runnerV1)
	s.actions = []*contracts.RunnerAction{{
		ID: "W-1", Attempt: 1, Kind: "tool", ExecutionID: "T-1", StepID: "tests", Workspace: r.ws("T-1"),
		LeaseExpiresAt: time.Now().Add(time.Hour),
		Tool: &contracts.ToolSpec{Evaluator: contracts.EvaluatorExitCode, TargetCommit: head,
			Command: []string{"sh", "-c", `touch "$0"; while [ ! -f "$1" ]; do sleep 0.01; done`, started, release}},
	}}
	w := newUpdatingWorker(t, s, runnerV1, func(c *Config, u *Updater) {
		c.Workdir, c.RepoRoot = r.workdir, r.clone
		u.CheckInterval = 5 * time.Millisecond
	})
	w.start(t)
	require.Eventually(t, func() bool { _, err := os.Stat(started); return err == nil }, 10*time.Second, 5*time.Millisecond)
	s.set(func() { s.version = runnerV2 })
	time.Sleep(50 * time.Millisecond) // several check intervals
	assert.Zero(t, s.count("download"), "no update while the action runs")
	assert.Empty(t, w.done)
	require.NoError(t, os.WriteFile(release, nil, 0o644))

	require.ErrorIs(t, w.wait(t), ErrRestartForUpdate)
	assertCurrent(t, w.home, runnerV2)
	s.set(func() {
		result, download := slices.Index(s.log, "result"), slices.Index(s.log, "download")
		assert.True(t, result >= 0 && result < download, "result published before updating: %v", s.log)
		assert.NotContains(t, s.log[result:], "next-action")
	})
}

func TestWorkerRetriesAFailedUpdateWithoutTakingWork(t *testing.T) {
	s := newUpdateServer(t, runnerV2)
	s.corrupt = true
	w := newUpdatingWorker(t, s, runnerV1)
	w.start(t)
	require.Eventually(t, func() bool { return s.count("download") >= 4 }, 10*time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return strings.HasPrefix(w.state(), "actualización fallida: ") }, 5*time.Second, time.Millisecond)
	assert.Contains(t, w.state(), "checksum mismatch")
	assertCurrent(t, w.home, runnerV1)
	assert.Zero(t, s.count("next-action"))

	s.set(func() { s.corrupt = false })
	require.ErrorIs(t, w.wait(t), ErrRestartForUpdate)
	assertCurrent(t, w.home, runnerV2)
	assert.Zero(t, s.count("next-action"))
	assert.Contains(t, w.logs.String(), "runner update failed")
	assert.Contains(t, w.logs.String(), "checksum mismatch")
}

// If the server goes back to the version of the runner while the update keeps
// failing, there is nothing left to do and work resumes.
func TestWorkerResumesWorkWhenTheUpdateIsNoLongerNeeded(t *testing.T) {
	s := newUpdateServer(t, runnerV2)
	s.corrupt = true
	w := newUpdatingWorker(t, s, runnerV1, func(_ *Config, u *Updater) {
		u.CheckInterval, u.RetryDelay, u.MaxRetryDelay = 5*time.Millisecond, time.Hour, time.Hour
	})
	w.start(t)
	require.Eventually(t, func() bool { return s.count("download") == 1 && s.count("version") >= 5 }, 10*time.Second, time.Millisecond)
	assert.Zero(t, s.count("next-action"))
	s.set(func() { s.version = runnerV1 })
	require.Eventually(t, func() bool { return s.count("next-action") >= 3 }, 5*time.Second, time.Millisecond)
	assert.Equal(t, "esperando trabajo", w.state())
	assert.Equal(t, 1, s.count("download"), "the retry waits")
	w.cancel()
	require.NoError(t, w.wait(t))
}

func TestUpdaterDoublesTheRetryWait(t *testing.T) {
	u := NewUpdater(nil, "", runnerV1, slog.New(slog.DiscardHandler))
	assert.Equal(t, time.Minute, u.CheckInterval)
	var waits []time.Duration
	for range 7 {
		waits = append(waits, u.failed())
	}
	assert.Equal(t, []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute}, waits)
	assert.False(t, u.ready())
}

func TestPresenceNotReadyWhileAnUpdateIsPending(t *testing.T) {
	p := newPresence(t, &fakeRegistry{}, presenceIdentity(t))
	p.RequireProject = false
	pending := true
	p.UpdatePending = func() bool { return pending }
	assert.False(t, p.Ready())
	pending = false
	assert.True(t, p.Ready())
}

func TestLogVersionDifference(t *testing.T) {
	s := newUpdateServer(t, runnerV2)
	api, err := client.NewRunner(s.url, &http.Client{Timeout: 30 * time.Second})
	require.NoError(t, err)
	var logs bytes.Buffer // read only after the function has returned
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		LogVersionDifference(ctx, api, runnerV1, time.Millisecond, slog.New(slog.NewTextHandler(&logs, nil)))
	}()
	assert.Eventually(t, func() bool { return s.count("version") >= 5 }, 5*time.Second, time.Millisecond)
	cancel()
	<-done
	assert.Equal(t, 1, strings.Count(logs.String(), "self-update is off"), logs.String())
	assert.Contains(t, logs.String(), runnerV2)
	assert.Zero(t, s.count("download"))
}

// A refusal asking for an update that /version does not back (it fails, or it
// still answers the version of the runner) is told once per streak and shown in
// the viewer, and it ends when the server accepts the runner again.
func TestWorkerReportsAnUnconfirmedUpdateRequired(t *testing.T) {
	const (
		warning = "asks for an update that its version does not confirm"
		state   = "actualización requerida: no se puede confirmar la versión del servidor"
	)
	for name, down := range map[string]bool{"version fails": true, "version is the runner's": false} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateServer(t, runnerV1)
			s.refuse, s.versionDown = true, down
			w := newUpdatingWorker(t, s, runnerV1) // checks every hour unless refused
			w.start(t)
			refused := func() {
				t.Helper()
				from := s.count("next-action")
				require.Eventually(t, func() bool { return s.count("next-action") >= from+4 }, 10*time.Second, time.Millisecond)
				require.Eventually(t, func() bool { return w.state() == state }, 5*time.Second, time.Millisecond)
			}
			accepted := func() {
				t.Helper()
				s.set(func() { s.refuse = false })
				require.Eventually(t, func() bool { return w.state() == "esperando trabajo" }, 10*time.Second, time.Millisecond)
			}
			refused()
			assert.GreaterOrEqual(t, s.count("version"), 4, "each refusal checks the version")
			accepted()
			s.set(func() { s.refuse = true })
			refused()
			w.cancel()
			require.NoError(t, w.wait(t), "no relaunch")
			assert.Equal(t, 2, strings.Count(w.logs.String(), warning), "once per streak: %s", w.logs.String())
			assert.Contains(t, w.logs.String(), contracts.CodeRunnerUpdateRequired)
			assert.Zero(t, s.count("download"))
			assert.False(t, w.updater.Pending())
			assertCurrent(t, w.home, runnerV1)
		})
	}
}

func TestWorkerUpdatesOnceTheRefusalIsConfirmed(t *testing.T) {
	s := newUpdateServer(t, runnerV2)
	s.versionDown = true
	w := newUpdatingWorker(t, s, runnerV1)
	w.start(t)
	require.Eventually(t, func() bool { return strings.HasPrefix(w.state(), "actualización requerida: ") }, 10*time.Second, time.Millisecond)
	var during string
	s.set(func() {
		s.onDownload = func() { during = w.state() }
		s.versionDown = false
	})
	require.ErrorIs(t, w.wait(t), ErrRestartForUpdate)
	assert.Equal(t, "actualizando", during)
	assertCurrent(t, w.home, runnerV2)
}
