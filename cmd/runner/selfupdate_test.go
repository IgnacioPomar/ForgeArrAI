package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/identity"
	"dor/internal/uuid"
	buildversion "dor/internal/version"
	"dor/pkg/contracts"
)

const (
	testV1 = "1.0.20261201+11111111"
	testV2 = "1.0.20261202+22222222"
)

// controlPlane is the part of the server a runner talks to while it has no work.
type controlPlane struct {
	mu       sync.Mutex
	version  string
	binaries map[string][]byte // by version
	// registers keeps every registration, and calls the requests in order.
	registers []contracts.RegisterRunnerRequest
	calls     []string
	// accepted counts the next-action calls not refused, by runner version.
	accepted  map[string]int
	downloads int
	url       string
}

func newControlPlane(t *testing.T, version string, binaries map[string][]byte) *controlPlane {
	t.Helper()
	s := &controlPlane{version: version, binaries: binaries, accepted: map[string]int{}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *controlPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body := s.binaries[s.version]
	sum := sha256.Sum256(body)
	sha := hex.EncodeToString(sum[:])
	runner := r.Header.Get(contracts.HeaderRunnerVersion)
	switch {
	case r.URL.Path == "/runner/v1/version":
		_ = json.NewEncoder(w).Encode(contracts.ServerVersionResponse{Version: s.version, Runners: []contracts.RunnerBinary{
			{OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: sha, Size: int64(len(body)), Path: "/bin"},
		}})
	case r.URL.Path == "/bin":
		s.downloads++
		w.Header().Set(contracts.HeaderChecksumSHA256, sha)
		_, _ = w.Write(body)
	case r.URL.Path == "/runner/v1/runners/register":
		var req contracts.RegisterRunnerRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.registers = append(s.registers, req)
		s.calls = append(s.calls, "register")
		_ = json.NewEncoder(w).Encode(contracts.RegisterRunnerResponse{Status: contracts.RegistrationMatched, Project: &contracts.ProjectRef{ID: "p1"}, HeartbeatIntervalS: 60})
	case strings.HasSuffix(r.URL.Path, "/deregister"):
		s.calls = append(s.calls, "deregister")
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/runner/v1/next-action":
		if buildversion.Admit(s.version, runner, r.Header.Get(contracts.HeaderRunnerUpdate) == contracts.RunnerUpdateAuto) != nil {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(contracts.ErrorResponse{Code: contracts.CodeRunnerUpdateRequired})
			return
		}
		s.accepted[runner]++
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (s *controlPlane) snapshot() (registers []contracts.RegisterRunnerRequest, downloads int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(registers, s.registers...), s.downloads
}

func (s *controlPlane) acceptedFrom(version string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accepted[version]
}

// install lays out home with binary as the current release of version.
func install(t *testing.T, home, version string, binary []byte) {
	t.Helper()
	release := filepath.Join(home, "releases", version)
	require.NoError(t, os.MkdirAll(release, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(release, "runner"), binary, 0o755))
	require.NoError(t, os.Symlink(filepath.Join("releases", version), filepath.Join(home, "current")))
}

func standIn(version string) []byte {
	return []byte("#!/bin/sh\n[ \"$1\" = version ] || exit 2\necho '" + version + "'\n")
}

// workingCopy is a fresh git repository for a runner to run in, with the
// environment of the surrounding runner, if any, cleared.
func workingCopy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	out, err := exec.Command("git", "init", "-q", dir).CombinedOutput()
	require.NoError(t, err, string(out))
	t.Setenv("HOME", t.TempDir())
	t.Setenv(identity.EnvDevcontainerID, uuid.NewV7())
	for _, name := range []string{identity.EnvInstanceID, envSelfUpdate, envInstallDir, "FORGE_RUNNER_TOKEN", "CLIENT_API_URL"} {
		t.Setenv(name, "")
	}
	return dir
}

func workerArgs(server, workdir string, extra ...string) []string {
	return append([]string{"--server", server, "--workdir", workdir, "--claude-bin", "/nonexistent/claude", "--codex-bin", "/nonexistent/codex"}, extra...)
}

func TestSelfUpdateHome(t *testing.T) {
	home := t.TempDir()
	install(t, home, testV1, standIn(testV1))
	executable := filepath.Join(home, "current", "runner")
	resolved, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)
	loose := filepath.Join(t.TempDir(), "runner")
	require.NoError(t, os.WriteFile(loose, standIn(testV1), 0o755))
	for name, tt := range map[string]struct {
		version, installDir, executable, want, warning string
	}{
		"detected":               {version: testV1, executable: executable, want: resolved},
		"install dir":            {version: testV1, installDir: home, executable: loose, want: home},
		"dev":                    {version: "dev", installDir: home, executable: executable, warning: "without a version"},
		"no layout":              {version: testV1, executable: loose, warning: "not installed"},
		"install dir not a home": {version: testV1, installDir: t.TempDir(), executable: executable, warning: "no current link"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			got := selfUpdateHome(slog.New(slog.NewTextHandler(&logs, nil)), tt.version, tt.installDir, tt.executable)
			assert.Equal(t, tt.want, got)
			if tt.warning == "" {
				assert.Empty(t, logs.String())
			} else {
				assert.Contains(t, logs.String(), "self-update disabled")
				assert.Contains(t, logs.String(), tt.warning)
			}
		})
	}
}

func TestEnvBool(t *testing.T) {
	const name = "RUNNER_TEST_BOOL"
	for value, want := range map[string]bool{"": true, "false": false, "0": false, "true": true} {
		t.Setenv(name, value)
		got, err := envBool(name, true)
		require.NoError(t, err)
		assert.Equal(t, want, got, "value %q", value)
	}
	t.Setenv(name, "nope")
	_, err := envBool(name, true)
	assert.ErrorContains(t, err, name)
}

func TestRelaunch(t *testing.T) {
	old := execFunc
	t.Cleanup(func() { execFunc = old })
	var path string
	var args, env []string
	execFunc = func(p string, a, e []string) error {
		path, args, env = p, a, e
		return syscall.ENOENT
	}
	given := []string{"A=1", identity.EnvInstanceID + "=old", "B=2"}
	err := relaunch("/opt/runner", []string{"runner", "worker", "--role", "x"}, given, "new")
	assert.ErrorIs(t, err, syscall.ENOENT)
	assert.Equal(t, "/opt/runner/current/runner", path)
	assert.Equal(t, []string{"runner", "worker", "--role", "x"}, args)
	assert.Equal(t, []string{"A=1", "B=2", identity.EnvInstanceID + "=new"}, env)
	assert.Equal(t, identity.EnvInstanceID+"=old", given[1], "the given environment is not modified")
}

func TestRunWorkerRelaunchesAfterUpdating(t *testing.T) {
	t.Run("new instance", func(t *testing.T) { testRunWorkerRelaunch(t, "") })
	// As a relaunched runner starts: with its instance in the environment.
	t.Run("instance from the environment", func(t *testing.T) { testRunWorkerRelaunch(t, uuid.NewV7()) })
}

// testRunWorkerRelaunch runs a worker that has to update, started with preset
// as FORGEARRAI_INSTANCE_ID (empty: unset).
func testRunWorkerRelaunch(t *testing.T, preset string) {
	dir := workingCopy(t)
	t.Chdir(dir)
	t.Setenv(identity.EnvInstanceID, preset) // restored after the test
	// A stand-in CLI that records the instance each of its runs inherits.
	inherited := filepath.Join(t.TempDir(), "inherited")
	claude := filepath.Join(t.TempDir(), "claude")
	require.NoError(t, os.WriteFile(claude, []byte("#!/bin/sh\necho \"${"+identity.EnvInstanceID+"-unset}\" >> '"+inherited+"'\necho 1.0\n"), 0o755))
	home := t.TempDir()
	install(t, home, testV1, standIn(testV1))
	s := newControlPlane(t, testV2, map[string][]byte{testV2: standIn(testV2)})

	oldVersion, oldExec := version, execFunc
	t.Cleanup(func() { version, execFunc = oldVersion, oldExec })
	version = testV1
	executed := 0
	execFunc = func(path string, args, env []string) error {
		executed++
		assert.Equal(t, filepath.Join(home, "current", "runner"), path)
		assert.Equal(t, os.Args, args)
		out, err := exec.Command(path, "version").Output()
		assert.NoError(t, err)
		assert.Equal(t, testV2+"\n", string(out))
		s.mu.Lock()
		defer s.mu.Unlock()
		assert.Equal(t, []string{"register", "deregister"}, s.calls, "presence left before the relaunch")
		instance := s.registers[0].Instance.ID
		if preset != "" {
			assert.Equal(t, preset, instance)
		}
		_, inEnvironment := os.LookupEnv(identity.EnvInstanceID)
		assert.False(t, inEnvironment, "the working runner does not keep the variable")
		var set []string
		for _, v := range env {
			if strings.HasPrefix(v, identity.EnvInstanceID+"=") {
				set = append(set, v)
			}
		}
		assert.Equal(t, []string{identity.EnvInstanceID + "=" + instance}, set)
		inst, err := identity.AcquireInstance(context.Background(), dir, identity.AcquireOptions{ID: instance})
		if assert.NoError(t, err, "the instance is free for the relaunched runner") {
			assert.NoError(t, inst.Release())
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, runWorker(ctx, workerArgs(s.url, t.TempDir(), "--install-dir", home, "--claude-bin", claude)))
	require.NoError(t, ctx.Err())
	assert.Equal(t, 1, executed)
	children, err := os.ReadFile(inherited)
	require.NoError(t, err)
	runs := strings.Fields(string(children))
	require.NotEmpty(t, runs)
	for _, got := range runs {
		assert.Equal(t, "unset", got, "children do not inherit the instance of the runner")
	}
}

// buildRunner compiles this command with the given version.
func buildRunner(t *testing.T, version string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runner")
	out, err := exec.Command("go", "build", "-ldflags", "-X main.version="+version, "-o", path, ".").CombinedOutput()
	require.NoError(t, err, string(out))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return b
}

type process struct {
	cmd  *exec.Cmd
	logs *os.File
	done chan error
}

// startRunner starts the installed runner of home as a real process.
func startRunner(t *testing.T, home, dir string, args []string) *process {
	t.Helper()
	logs, err := os.Create(filepath.Join(t.TempDir(), "runner.log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = logs.Close() })
	cmd := exec.Command(filepath.Join(home, "current", "runner"), append([]string{"worker"}, args...)...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, logs, logs
	require.NoError(t, cmd.Start())
	p := &process{cmd: cmd, logs: logs, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		if t.Failed() {
			b, _ := os.ReadFile(logs.Name())
			t.Log(string(b))
		}
	})
	return p
}

func (p *process) stop(t *testing.T) {
	t.Helper()
	require.NoError(t, p.cmd.Process.Signal(syscall.SIGTERM))
	select {
	case err := <-p.done:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("the runner did not stop")
	}
}

// An installed runner follows the server, forwards and back, as the same
// process and instance; with --self-update=false it stays as it is.
func TestInstalledRunnerFollowsTheServer(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the runner")
	}
	binaries := map[string][]byte{testV1: buildRunner(t, testV1), testV2: buildRunner(t, testV2)}

	t.Run("self-update", func(t *testing.T) {
		dir, home, workdir := workingCopy(t), t.TempDir(), t.TempDir()
		install(t, home, testV1, binaries[testV1])
		s := newControlPlane(t, testV2, binaries)
		p := startRunner(t, home, dir, workerArgs(s.url, workdir))

		require.Eventually(t, func() bool { return s.acceptedFrom(testV2) > 0 }, 30*time.Second, 20*time.Millisecond)
		s.mu.Lock()
		s.version = testV1 // the server is rolled back
		s.mu.Unlock()
		before := s.acceptedFrom(testV1)
		require.Eventually(t, func() bool { return s.acceptedFrom(testV1) > before }, 30*time.Second, 20*time.Millisecond)

		registers, downloads := s.snapshot()
		require.Len(t, registers, 3)
		for i, want := range []string{testV1, testV2, testV1} {
			assert.Equal(t, want, registers[i].Host.RunnerVersion)
			assert.Equal(t, registers[0].Instance.ID, registers[i].Instance.ID)
			assert.Equal(t, registers[0].WorkingCopy.ID, registers[i].WorkingCopy.ID)
		}
		assert.Equal(t, 1, downloads, "the previous release is reused")
		link, err := os.Readlink(filepath.Join(home, "current"))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join("releases", testV1), link)
		p.stop(t) // the process started is still the one running
	})

	t.Run("disabled", func(t *testing.T) {
		dir, home, workdir := workingCopy(t), t.TempDir(), t.TempDir()
		install(t, home, testV1, binaries[testV1])
		s := newControlPlane(t, testV2, binaries)
		t.Setenv(envSelfUpdate, "false")
		p := startRunner(t, home, dir, workerArgs(s.url, workdir))

		// Same major without self-update: the server still gives it work.
		require.Eventually(t, func() bool { return s.acceptedFrom(testV1) >= 2 }, 30*time.Second, 20*time.Millisecond)
		p.stop(t)
		registers, downloads := s.snapshot()
		assert.Len(t, registers, 1)
		assert.Zero(t, downloads)
		logs, err := os.ReadFile(p.logs.Name())
		require.NoError(t, err)
		assert.Contains(t, string(logs), "self-update is off")
	})
}
