package selfupdate

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dor/pkg/client"
	"dor/pkg/contracts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ Fetcher = (*client.Runner)(nil)

const (
	v1 = "1.0.20261201+11111111"
	v2 = "1.0.20261202+22222222"

	helperHome   = "SELFUPDATE_TEST_HOME"
	helperServer = "SELFUPDATE_TEST_SERVER"
	helperTarget = "SELFUPDATE_TEST_TARGET"
)

// script is a stand-in runner binary that answers "version" with out.
func script(out string) string {
	return fmt.Sprintf("#!/bin/sh\n[ \"$1\" = version ] || exit 2\necho '%s'\n", out)
}

// fakeServer serves the version and download endpoints for one binary. The
// settings are fixed before it starts serving.
type fakeServer struct {
	version string
	body    string
	sha     string // announced checksum; empty: that of body
	size    int64  // announced size; 0: that of body
	cut     bool   // send half the body and drop the connection
	status  int    // if not 0, every request fails with it
	noBin   bool   // offer no binary
	// onDownload, if set, runs before the body is sent.
	onDownload func()

	mu                  sync.Mutex
	versions, downloads int
	url                 string
}

// Each setup may change its answers.
func newServer(t *testing.T, version string, setup ...func(*fakeServer)) *fakeServer {
	t.Helper()
	s := &fakeServer{version: version, body: script(version)}
	for _, f := range setup {
		f(s)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func checksum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (s *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	sha, size := s.sha, s.size
	if sha == "" {
		sha = checksum(s.body)
	}
	if size == 0 {
		size = int64(len(s.body))
	}
	switch r.URL.Path {
	case "/runner/v1/version":
		s.mu.Lock()
		s.versions++
		s.mu.Unlock()
		out := contracts.ServerVersionResponse{Version: s.version, Runners: []contracts.RunnerBinary{}}
		if !s.noBin {
			out.Runners = append(out.Runners, contracts.RunnerBinary{OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: sha, Size: size, Path: "/bin"})
		}
		_ = json.NewEncoder(w).Encode(out)
	case "/bin":
		s.mu.Lock()
		s.downloads++
		s.mu.Unlock()
		if s.onDownload != nil {
			s.onDownload()
		}
		w.Header().Set(contracts.HeaderChecksumSHA256, sha)
		w.Header().Set("Content-Length", strconv.Itoa(len(s.body)))
		if s.cut {
			_, _ = io.WriteString(w, s.body[:len(s.body)/2])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, s.body)
	default:
		http.NotFound(w, r)
	}
}

func (s *fakeServer) requests() (versions, downloads int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.versions, s.downloads
}

func (s *fakeServer) fetcher(t *testing.T) *client.Runner {
	t.Helper()
	c, err := client.NewRunner(s.url, &http.Client{Timeout: 30 * time.Second})
	require.NoError(t, err)
	return c
}

func ensure(t *testing.T, home string, s *fakeServer) error {
	t.Helper()
	return Ensure(context.Background(), home, s.version, s.fetcher(t))
}

// assertInstalled checks that current points at a complete release of version
// and that no temporary is left.
func assertInstalled(t *testing.T, home, version string) {
	t.Helper()
	link, err := os.Readlink(filepath.Join(home, "current"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("releases", version), link)
	binary := filepath.Join(home, "current", "runner")
	body, err := os.ReadFile(binary)
	require.NoError(t, err)
	assert.Equal(t, script(version), string(body))
	st, err := os.Stat(binary)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())
	st, err = os.Stat(filepath.Join(home, "releases", version))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())
	assertNoTemporaries(t, home)
}

func assertNoTemporaries(t *testing.T, home string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(home, "releases", ".tmp-*"))
	require.NoError(t, err)
	assert.Empty(t, left)
	_, err = os.Lstat(filepath.Join(home, "current.tmp"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestEnsureInstalls(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, ensure(t, home, newServer(t, v1)))
	assertInstalled(t, home, v1)
	require.NoError(t, ensure(t, home, newServer(t, v2)))
	assertInstalled(t, home, v2)
	assert.FileExists(t, filepath.Join(home, "releases", v1, "runner"), "the previous release stays")
}

func TestEnsureInstalledDownloadsNothing(t *testing.T) {
	home := t.TempDir()
	s := newServer(t, v1)
	require.NoError(t, ensure(t, home, s))
	require.NoError(t, ensure(t, home, s))
	versions, downloads := s.requests()
	assert.Equal(t, 1, versions)
	assert.Equal(t, 1, downloads)
	assertInstalled(t, home, v1)
}

func TestEnsureRollsBack(t *testing.T) {
	t.Run("to an installed version", func(t *testing.T) {
		home := t.TempDir()
		old := newServer(t, v1)
		require.NoError(t, ensure(t, home, old))
		require.NoError(t, ensure(t, home, newServer(t, v2)))
		require.NoError(t, ensure(t, home, old))
		assertInstalled(t, home, v1)
		_, downloads := old.requests()
		assert.Equal(t, 1, downloads)
	})
	t.Run("to a version never installed", func(t *testing.T) {
		home := t.TempDir()
		require.NoError(t, ensure(t, home, newServer(t, v2)))
		require.NoError(t, ensure(t, home, newServer(t, v1)))
		assertInstalled(t, home, v1)
	})
}

func TestEnsureFailureKeepsCurrent(t *testing.T) {
	old := versionTimeout
	t.Cleanup(func() { versionTimeout = old })
	versionTimeout = 2 * time.Second

	tests := []struct {
		name  string
		broke func(*fakeServer)
		want  string
	}{
		{"wrong sha256", func(s *fakeServer) { s.sha = checksum("other") }, "checksum mismatch"},
		{"truncated download", func(s *fakeServer) { s.cut = true }, "download-runner"},
		{"fewer bytes than announced", func(s *fakeServer) { s.size = int64(len(s.body)) + 1 }, "server announced"},
		{"more bytes than announced", func(s *fakeServer) { s.size = int64(len(s.body)) - 1 }, "exceeds"},
		{"another version", func(s *fakeServer) { s.body = script("1.0.20261203+33333333") }, `got "1.0.20261203+33333333"`},
		{"version command fails", func(s *fakeServer) { s.body = "#!/bin/sh\nexit 1\n" }, "runner version"},
		{"not executable content", func(s *fakeServer) { s.body = "garbage" }, "runner version"},
		{"version command hangs", func(s *fakeServer) { s.body = "#!/bin/sh\nexec sleep 60\n" }, "deadline exceeded"},
		{"server error", func(s *fakeServer) { s.status = http.StatusInternalServerError }, "500"},
		{"no binary for the platform", func(s *fakeServer) { s.noBin = true }, "offers no runner binary"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			require.NoError(t, ensure(t, home, newServer(t, v1)))
			s := newServer(t, v2, tt.broke)
			err := ensure(t, home, s)
			require.ErrorContains(t, err, tt.want)
			assertInstalled(t, home, v1)
			assert.NoDirExists(t, filepath.Join(home, "releases", v2))
		})
	}
}

func TestEnsureRepairsBrokenRelease(t *testing.T) {
	tests := map[string]func(t *testing.T, binary string){
		"missing binary": func(t *testing.T, binary string) { require.NoError(t, os.Remove(binary)) },
		"empty binary":   func(t *testing.T, binary string) { require.NoError(t, os.Truncate(binary, 0)) },
		"not executable": func(t *testing.T, binary string) { require.NoError(t, os.Chmod(binary, 0o644)) },
	}
	for name, damage := range tests {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			s := newServer(t, v1)
			require.NoError(t, ensure(t, home, s))
			damage(t, filepath.Join(home, "releases", v1, "runner"))
			require.NoError(t, ensure(t, home, s))
			assertInstalled(t, home, v1)
			_, downloads := s.requests()
			assert.Equal(t, 2, downloads)
		})
	}
}

func TestEnsureRemovesLeftovers(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "releases", ".tmp-killed"), 0o755))
	require.NoError(t, os.Symlink("releases/gone", filepath.Join(home, "current.tmp")))
	require.NoError(t, ensure(t, home, newServer(t, v1)))
	assertInstalled(t, home, v1)
}

func TestEnsureRejectsInvalidVersion(t *testing.T) {
	home := t.TempDir()
	s := newServer(t, v1)
	for _, target := range []string{"", ".", "..", ".tmp-x", "../x", "a/b", " " + v1} {
		assert.ErrorContains(t, Ensure(context.Background(), home, target, s.fetcher(t)), "invalid version", "target %q", target)
	}
	versions, _ := s.requests()
	assert.Zero(t, versions)
	assert.NoFileExists(t, filepath.Join(home, "current"))
}

// TestHelperEnsure is not a test: it is the body of the subprocess the
// concurrency tests start.
func TestHelperEnsure(t *testing.T) {
	home := os.Getenv(helperHome)
	if home == "" {
		t.Skip("helper process of the concurrency tests")
	}
	c, err := client.NewRunner(os.Getenv(helperServer), &http.Client{Timeout: 30 * time.Second})
	require.NoError(t, err)
	fmt.Println("ready")
	require.NoError(t, Ensure(context.Background(), home, os.Getenv(helperTarget), c))
}

// startHelper runs Ensure in another process and returns once it is about to
// call it. The returned function waits for the process to end.
func startHelper(t *testing.T, home string, s *fakeServer) (*exec.Cmd, func() error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperEnsure$", "-test.v")
	cmd.Env = append(os.Environ(), helperHome+"="+home, helperServer+"="+s.url, helperTarget+"="+s.version)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	var out strings.Builder
	lines := bufio.NewScanner(stdout)
	ready := false
	for !ready && lines.Scan() {
		out.WriteString(lines.Text() + "\n")
		ready = lines.Text() == "ready"
	}
	require.True(t, ready, "helper did not start:\n%s", out.String())
	done := make(chan error, 1)
	go func() {
		for lines.Scan() {
			out.WriteString(lines.Text() + "\n")
		}
		if err := cmd.Wait(); err != nil {
			done <- fmt.Errorf("helper: %w\n%s", err, out.String())
			return
		}
		done <- nil
	}()
	var once sync.Once
	var result error
	wait := func() error {
		once.Do(func() { result = <-done })
		return result
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = wait()
	})
	return cmd, wait
}

func TestEnsureConcurrent(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, ensure(t, home, newServer(t, v1)))
	// Slow enough for the others to arrive while the first one downloads.
	s := newServer(t, v2, func(s *fakeServer) {
		s.onDownload = func() { time.Sleep(300 * time.Millisecond) }
	})

	_, wait := startHelper(t, home, s)
	const goroutines = 4
	errs := make(chan error, goroutines)
	fetch := s.fetcher(t)
	for range goroutines {
		go func() { errs <- Ensure(context.Background(), home, v2, fetch) }()
	}
	for range goroutines {
		assert.NoError(t, <-errs)
	}
	require.NoError(t, wait())
	assertInstalled(t, home, v2)
	_, downloads := s.requests()
	assert.Equal(t, 1, downloads)
}

// The lock holds across processes, and a process killed halfway neither keeps
// it nor leaves anything behind after the next Ensure.
func TestEnsureLockAcrossProcesses(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, ensure(t, home, newServer(t, v1)))

	downloading, release := make(chan struct{}), make(chan struct{})
	stuck := newServer(t, v2, func(s *fakeServer) {
		s.onDownload = func() {
			close(downloading)
			<-release
		}
	})
	cmd, wait := startHelper(t, home, stuck)
	t.Cleanup(func() { close(release) }) // runs before the server closes
	select {
	case <-downloading:
	case <-time.After(20 * time.Second):
		t.Fatal("the helper did not start the download")
	}

	good := newServer(t, v2)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, Ensure(ctx, home, v2, good.fetcher(t)), context.DeadlineExceeded)
	versions, _ := good.requests()
	assert.Zero(t, versions)
	link, err := os.Readlink(filepath.Join(home, "current"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("releases", v1), link)

	require.NoError(t, cmd.Process.Kill())
	require.Error(t, wait())
	left, err := filepath.Glob(filepath.Join(home, "releases", ".tmp-*"))
	require.NoError(t, err)
	assert.Len(t, left, 1, "the killed process left its temporary")

	require.NoError(t, ensure(t, home, good))
	assertInstalled(t, home, v2)
}

func TestDetectHome(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, ensure(t, home, newServer(t, v1)))

	for _, path := range []string{
		filepath.Join(home, "releases", v1, "runner"),
		filepath.Join(home, "current", "runner"),
	} {
		got, ok := DetectHome(path)
		assert.True(t, ok, path)
		assert.Equal(t, home, got, path)
	}

	link := filepath.Join(t.TempDir(), "runner")
	require.NoError(t, os.Symlink(filepath.Join(home, "current", "runner"), link))
	got, ok := DetectHome(link)
	assert.True(t, ok)
	assert.Equal(t, home, got)

	file := func(parts ...string) string {
		path := filepath.Join(parts...)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, nil, 0o755))
		return path
	}
	noCurrent := t.TempDir()
	currentDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(currentDir, "current"), 0o755))
	for _, path := range []string{
		file(t.TempDir(), "runner"),
		file(home, "releases", v1, "other"),
		file(home, "versions", v1, "runner"),
		file(home, "releases", ".tmp-1", "runner"),
		file(noCurrent, "releases", v1, "runner"),
		file(currentDir, "releases", v1, "runner"),
		filepath.Join(home, "releases", "missing", "runner"),
	} {
		_, ok := DetectHome(path)
		assert.False(t, ok, path)
	}
}
