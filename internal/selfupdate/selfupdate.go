// Package selfupdate installs versions of the runner binary in a home with the
// layout
//
//	<home>/releases/<version>/runner
//	<home>/current -> releases/<version>
//	<home>/.update.lock
//
// A release only appears under its name once it has been downloaded and
// verified, and current is replaced by a rename, so whoever reads the home at
// any moment finds a complete version.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"dor/pkg/contracts"
)

const (
	releasesDir = "releases"
	currentLink = "current"
	currentTmp  = "current.tmp"
	lockFile    = ".update.lock"
	binaryName  = "runner"
	// tmpPrefix starts the name of the directories a release is prepared in.
	tmpPrefix = ".tmp-"

	lockRetry = 50 * time.Millisecond
	// busyRetries bounds the retries of an execution that fails with ETXTBSY: a
	// child forked by another goroutine while the binary was being written holds
	// it open for writing until that child execs.
	busyRetries = 50
	busyRetry   = 20 * time.Millisecond
)

// versionTimeout bounds "runner version". A variable so tests can shorten it.
var versionTimeout = 10 * time.Second

// Fetcher gets runner binaries from the server. *client.Runner implements it.
type Fetcher interface {
	// Version returns the server version and the runner binaries it offers.
	Version(ctx context.Context) (contracts.ServerVersionResponse, error)
	// DownloadRunner writes to w the binary at path (RunnerBinary.Path).
	DownloadRunner(ctx context.Context, path string, w io.Writer) (string, error)
}

// DetectHome returns the home executable is installed in. ok is false unless
// executable, once its symbolic links are resolved, is
// <home>/releases/<version>/runner and <home>/current exists as a link.
func DetectHome(executable string) (home string, ok bool) {
	abs, err := filepath.Abs(executable)
	if err != nil {
		return "", false
	}
	path, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	release := filepath.Dir(path)
	releases := filepath.Dir(release)
	if filepath.Base(path) != binaryName || filepath.Base(releases) != releasesDir || !validName(filepath.Base(release)) {
		return "", false
	}
	home = filepath.Dir(releases)
	if !IsHome(home) {
		return "", false
	}
	return home, true
}

// IsHome reports whether home has the layout: <home>/current exists as a link.
func IsHome(home string) bool {
	st, err := os.Lstat(filepath.Join(home, currentLink))
	return err == nil && st.Mode()&fs.ModeSymlink != 0
}

// CurrentBinary is the path of the runner in the release <home>/current points
// at.
func CurrentBinary(home string) string {
	return filepath.Join(home, currentLink, binaryName)
}

// Ensure leaves <home>/current pointing at a complete and verified release of
// version target, newer or older than the present one. An installed release
// that still reports target is reused without asking fetch for anything;
// otherwise the binary is downloaded, and its size, its SHA-256 and the output
// of its "version" command are checked before it is installed.
//
// On error current is left as it was. Concurrent calls on the same home, from
// this or other processes, run one at a time; waiting for the turn ends when
// ctx does.
func Ensure(ctx context.Context, home, target string, fetch Fetcher) error {
	if !validName(target) {
		return fmt.Errorf("selfupdate: invalid version %q", target)
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return fmt.Errorf("selfupdate: %w", err)
	}
	releases := filepath.Join(home, releasesDir)
	if err := os.MkdirAll(releases, 0o755); err != nil {
		return fmt.Errorf("selfupdate: %w", err)
	}
	unlock, err := lock(ctx, filepath.Join(home, lockFile))
	if err != nil {
		return fmt.Errorf("selfupdate: lock %s: %w", home, err)
	}
	defer unlock()

	if err := removeLeftovers(releases); err != nil {
		return fmt.Errorf("selfupdate: %w", err)
	}
	release := filepath.Join(releases, target)
	if err := checkInstalled(ctx, filepath.Join(release, binaryName), target); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("selfupdate: %w", ctx.Err())
		}
		if err := install(ctx, releases, target, fetch); err != nil {
			return fmt.Errorf("selfupdate: install %s: %w", target, err)
		}
	}
	if err := pointCurrent(home, target); err != nil {
		return fmt.Errorf("selfupdate: switch to %s: %w", target, err)
	}
	return nil
}

// validName reports whether version can name a release directory. Names
// starting with a dot are kept for temporaries.
func validName(version string) bool {
	return version != "" && !strings.HasPrefix(version, ".") && !strings.ContainsAny(version, "/\x00") &&
		strings.TrimSpace(version) == version
}

// lock takes the exclusive lock of path, waiting for it while ctx lasts.
func lock(ctx context.Context, path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				// Explicit: a child forked meanwhile may still share the descriptor.
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(lockRetry):
		}
	}
}

// removeLeftovers deletes the temporaries of updates that were killed. Only the
// holder of the lock creates them, so under the lock none is in use.
func removeLeftovers(releases string) error {
	entries, err := os.ReadDir(releases)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tmpPrefix) {
			if err := os.RemoveAll(filepath.Join(releases, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkInstalled returns nil when binary is an executable file that reports
// version.
func checkInstalled(ctx context.Context, binary, version string) error {
	st, err := os.Lstat(binary)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o100 == 0 {
		return fmt.Errorf("%s is not an executable file", binary)
	}
	return checkVersion(ctx, binary, version)
}

// checkVersion runs "binary version" and compares its output with want.
func checkVersion(ctx context.Context, binary, want string) error {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	var out []byte
	var err error
	for attempt := 0; ; attempt++ {
		cmd := exec.CommandContext(ctx, binary, "version")
		// A grandchild keeping the output open must not outlast the timeout.
		cmd.WaitDelay = time.Second
		out, err = cmd.Output()
		if !errors.Is(err, syscall.ETXTBSY) || attempt >= busyRetries {
			break
		}
		time.Sleep(busyRetry)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("runner version: %w", ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("runner version: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		return fmt.Errorf("runner version: got %q, want %q", got, want)
	}
	return nil
}

// install downloads and verifies the binary of version target in a temporary
// directory of releases and renames it into place. The temporary is removed
// whatever happens.
func install(ctx context.Context, releases, target string, fetch Fetcher) (err error) {
	offer, err := fetch.Version(ctx)
	if err != nil {
		return err
	}
	bin, err := platformBinary(offer)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(releases, tmpPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if rmErr := os.RemoveAll(tmp); rmErr != nil {
			err = errors.Join(err, rmErr)
		}
	}()
	// MkdirTemp creates it private; this directory becomes the release.
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	path := filepath.Join(tmp, binaryName)
	if err := download(ctx, fetch, bin, path); err != nil {
		return err
	}
	if err := checkVersion(ctx, path, target); err != nil {
		return err
	}

	release := filepath.Join(releases, target)
	st, err := os.Lstat(release)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := syncDir(tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, release); err != nil {
			return err
		}
	case err != nil:
		return err
	case !st.IsDir():
		return fmt.Errorf("%s exists and is not a directory", release)
	default:
		// A broken release, which current may point at: replacing just its binary
		// is atomic and never leaves the release missing.
		if err := os.Rename(path, filepath.Join(release, binaryName)); err != nil {
			return err
		}
		if err := syncDir(release); err != nil {
			return err
		}
	}
	return syncDir(releases)
}

// platformBinary picks the binary offered for the platform this process runs on.
func platformBinary(offer contracts.ServerVersionResponse) (contracts.RunnerBinary, error) {
	for _, b := range offer.Runners {
		if b.OS == runtime.GOOS && b.Arch == runtime.GOARCH {
			return b, nil
		}
	}
	return contracts.RunnerBinary{}, fmt.Errorf("server %s offers no runner binary for %s/%s", offer.Version, runtime.GOOS, runtime.GOARCH)
}

// download writes bin to path, checks it against the announced size and
// SHA-256, and makes it executable.
func download(ctx context.Context, fetch Fetcher, bin contracts.RunnerBinary, path string) (err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	w := &checkedWriter{w: f, hash: sha256.New(), limit: bin.Size}
	if _, err := fetch.DownloadRunner(ctx, bin.Path, w); err != nil {
		return err
	}
	if w.n != bin.Size {
		return fmt.Errorf("downloaded %d bytes, server announced %d", w.n, bin.Size)
	}
	if got := hex.EncodeToString(w.hash.Sum(nil)); !strings.EqualFold(got, bin.SHA256) {
		return fmt.Errorf("checksum mismatch: got %s, server announced %q", got, bin.SHA256)
	}
	if err := f.Chmod(0o755); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	closing := f
	f = nil
	return closing.Close()
}

// checkedWriter hashes and counts what is written, and refuses to write past
// limit so a wrong download cannot fill the disk.
type checkedWriter struct {
	w     io.Writer
	hash  hash.Hash
	limit int64
	n     int64
}

func (c *checkedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > c.limit-c.n {
		return 0, fmt.Errorf("download exceeds the %d bytes announced by the server", c.limit)
	}
	n, err := c.w.Write(p)
	c.hash.Write(p[:n])
	c.n += int64(n)
	return n, err
}

// pointCurrent atomically makes <home>/current a relative link to the release
// of version target.
func pointCurrent(home, target string) (err error) {
	tmp := filepath.Join(home, currentTmp)
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Symlink(filepath.Join(releasesDir, target), tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(home, currentLink)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(home)
}

// syncDir makes the entries of dir durable.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
