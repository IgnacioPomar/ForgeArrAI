package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"dor/internal/version"
	"dor/pkg/contracts"
)

// The only platform the server has a runner binary for.
const (
	runnerOS   = "linux"
	runnerArch = "amd64"
	// runnerBinaryName is the file looked up in Deps.RunnerDir.
	runnerBinaryName = "runner-" + runnerOS + "-" + runnerArch
	runnerBinaryPath = "/runner/v1/runner-binary/" + runnerOS + "/" + runnerArch
)

// CodeRunnerBinaryNotFound means the server has no runner binary for the
// requested platform.
const CodeRunnerBinaryNotFound = "runner_binary_not_found"

// runnerBinary serves the runner binary of a directory. Its checksum is
// computed once and cached for as long as the file stays the same.
type runnerBinary struct {
	dir string

	mu   sync.Mutex
	info fs.FileInfo // of the file sum belongs to; nil before the first sum
	sum  string
}

// open returns the binary, positioned at its start, with its size and
// checksum. It returns an error matching fs.ErrNotExist when there is none.
// The caller closes the file.
func (b *runnerBinary) open() (*os.File, int64, string, error) {
	if b.dir == "" {
		return nil, 0, "", fs.ErrNotExist
	}
	path := filepath.Join(b.dir, runnerBinaryName)
	// Checked before opening: opening a FIFO would block.
	st, err := os.Stat(path)
	if err != nil {
		return nil, 0, "", err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, "", fmt.Errorf("%s is not a regular file: %w", path, fs.ErrNotExist)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, "", err
	}
	size, sum, err := b.checksum(f)
	if err != nil {
		_ = f.Close()
		return nil, 0, "", err
	}
	return f, size, sum, nil
}

// checksum returns the size and checksum of f, leaving it at its start.
func (b *runnerBinary) checksum(f *os.File) (int64, string, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.info != nil && os.SameFile(b.info, st) && b.info.Size() == st.Size() && b.info.ModTime().Equal(st.ModTime()) {
		return st.Size(), b.sum, nil
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	if n != st.Size() {
		return 0, "", fmt.Errorf("%s changed while it was read", f.Name())
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	b.info, b.sum = st, hex.EncodeToString(h.Sum(nil))
	return n, b.sum, nil
}

func (a *api) runnerBinaryRoutes(mux *http.ServeMux) {
	bin := &runnerBinary{dir: a.deps.RunnerDir}
	mux.HandleFunc("GET /runner/v1/version", func(w http.ResponseWriter, _ *http.Request) {
		a.serverVersion(w, bin)
	})
	mux.HandleFunc("GET /runner/v1/runner-binary/{os}/{arch}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("os") != runnerOS || r.PathValue("arch") != runnerArch {
			a.fail(w, http.StatusNotFound, CodeRunnerBinaryNotFound)
			return
		}
		a.downloadRunner(w, bin)
	})
}

func (a *api) serverVersion(w http.ResponseWriter, bin *runnerBinary) {
	out := contracts.ServerVersionResponse{Version: a.deps.ServerVersion, Runners: []contracts.RunnerBinary{}}
	if out.Version == "" {
		out.Version = "dev"
	}
	if major, ok := version.Parse(out.Version); ok {
		out.Major = &major
	}
	f, size, sum, err := bin.open()
	switch {
	case err == nil:
		_ = f.Close()
		out.Runners = append(out.Runners, contracts.RunnerBinary{OS: runnerOS, Arch: runnerArch, SHA256: sum, Size: size, Path: runnerBinaryPath})
	case !errors.Is(err, fs.ErrNotExist):
		a.log.Error("read runner binary", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) downloadRunner(w http.ResponseWriter, bin *runnerBinary) {
	f, size, sum, err := bin.open()
	if errors.Is(err, fs.ErrNotExist) {
		a.fail(w, http.StatusNotFound, CodeRunnerBinaryNotFound)
		return
	}
	if err != nil {
		a.log.Error("read runner binary", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set(contracts.HeaderChecksumSHA256, sum)
	// The status is already sent: a failure here truncates the body, which the
	// client detects by its length.
	if _, err := io.CopyN(w, f, size); err != nil {
		a.log.Warn("send runner binary", "error", err)
	}
}
