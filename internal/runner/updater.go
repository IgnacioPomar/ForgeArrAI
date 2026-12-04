package runner

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"dor/internal/selfupdate"
	"dor/internal/version"
)

// ErrRestartForUpdate is returned by Worker.Run once <home>/current holds the
// version of the server: the process must relaunch itself from there.
var ErrRestartForUpdate = errors.New("runner updated: relaunch from the new version")

const (
	// DefaultVersionCheckInterval is how often the server version is asked for.
	DefaultVersionCheckInterval = time.Minute
	// A failed update is retried after DefaultUpdateRetry, doubling the wait up
	// to DefaultUpdateRetryMax.
	DefaultUpdateRetry    = 30 * time.Second
	DefaultUpdateRetryMax = 10 * time.Minute

	versionCheckTimeout = 10 * time.Second
	// updateTimeout bounds one attempt, including the wait for another process
	// updating the same home.
	updateTimeout = 15 * time.Minute
)

// Updater follows the version of the server and moves the install home of the
// runner to it. While the server runs another version the update is pending:
// the worker takes no work and, between actions, installs that version. Newer
// and older versions are treated alike, so the runner follows a rollback.
//
// The worker goroutine drives it; only Pending may be called from others.
type Updater struct {
	// CheckInterval, RetryDelay and MaxRetryDelay may be changed before the
	// worker runs.
	CheckInterval time.Duration
	RetryDelay    time.Duration
	MaxRetryDelay time.Duration

	fetch   selfupdate.Fetcher
	home    string
	version string
	log     *slog.Logger

	mu     sync.Mutex
	target string // server version to move to; empty: nothing pending

	checked     time.Time // last time the server was asked
	checkFailed bool      // the last check failed and it was logged
	delay       time.Duration
	retryAt     time.Time // no attempt before this
}

// NewUpdater builds the updater of the runner of version own installed in home
// (see selfupdate). fetch downloads the binaries, so its timeout must allow it.
func NewUpdater(fetch selfupdate.Fetcher, home, own string, log *slog.Logger) *Updater {
	return &Updater{
		CheckInterval: DefaultVersionCheckInterval,
		RetryDelay:    DefaultUpdateRetry,
		MaxRetryDelay: DefaultUpdateRetryMax,
		fetch:         fetch, home: home, version: own, log: log,
	}
}

// Pending reports whether the server runs another version than this process.
func (u *Updater) Pending() bool { return u.pendingTarget() != "" }

func (u *Updater) pendingTarget() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.target
}

func (u *Updater) due() bool { return time.Since(u.checked) >= u.CheckInterval }

// check asks the server for its version. When it cannot be asked, what was
// known stays. A server without a version (dev) asks for no update: its runner
// could never update itself again.
func (u *Updater) check(ctx context.Context) {
	u.checked = time.Now()
	cctx, cancel := context.WithTimeout(ctx, versionCheckTimeout)
	defer cancel()
	offer, err := u.fetch.Version(cctx)
	if err != nil {
		if ctx.Err() == nil && !u.checkFailed {
			u.checkFailed = true
			u.log.Warn("cannot ask the server version", "error", err)
		}
		return
	}
	u.checkFailed = false
	target := offer.Version
	if target == u.version || !version.Versioned(target) {
		target = ""
	}
	u.mu.Lock()
	previous := u.target
	u.target = target
	u.mu.Unlock()
	if target == previous {
		return
	}
	// Another target starts over: the failures of the previous one say nothing
	// about it.
	u.delay, u.retryAt = 0, time.Time{}
	if target == "" {
		u.log.Info("runner update no longer needed", "version", u.version, "server_version", offer.Version)
		return
	}
	u.log.Info("the server runs another version: no more work until the runner is updated", "version", u.version, "server_version", target)
}

// ready reports whether it is time to try the update.
func (u *Updater) ready() bool { return !time.Now().Before(u.retryAt) }

// apply installs target and points current at it.
func (u *Updater) apply(ctx context.Context, target string) error {
	ctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()
	return selfupdate.Ensure(ctx, u.home, target, u.fetch)
}

// failed schedules the next attempt and returns how long it waits.
func (u *Updater) failed() time.Duration {
	if u.delay <= 0 {
		u.delay = u.RetryDelay
	} else {
		u.delay *= 2
	}
	u.delay = min(u.delay, u.MaxRetryDelay)
	u.retryAt = time.Now().Add(u.delay)
	return u.delay
}

// update makes one attempt at the pending update, if it is time for it, and
// reports whether the process must relaunch. It is only called between actions.
func (w *Worker) update(ctx context.Context) bool {
	u := w.cfg.Updater
	target := u.pendingTarget()
	if target == "" || !u.ready() {
		return false
	}
	w.hub.UpdateStatus(func(s *Status) { s.State = "actualizando" })
	w.log.Info("updating the runner", "version", u.version, "target", target)
	if err := u.apply(ctx, target); err != nil {
		if ctx.Err() != nil {
			return false
		}
		wait := u.failed()
		w.log.Error("runner update failed", "target", target, "error", err, "retry_in", wait)
		w.hub.UpdateStatus(func(s *Status) { s.State = "actualización fallida: " + err.Error() })
		return false
	}
	w.log.Info("runner updated: relaunching", "version", target)
	return true
}

// LogVersionDifference is what a runner that does not update itself does: it
// asks for the server version every interval until ctx ends and logs, once per
// server version, that it differs from own. It never replaces anything.
func LogVersionDifference(ctx context.Context, fetch selfupdate.Fetcher, own string, interval time.Duration, log *slog.Logger) {
	logged := ""
	for ctx.Err() == nil {
		cctx, cancel := context.WithTimeout(ctx, versionCheckTimeout)
		offer, err := fetch.Version(cctx)
		cancel()
		switch {
		case err != nil:
			log.Debug("cannot ask the server version", "error", err)
		case offer.Version == own:
			logged = ""
		case offer.Version != logged:
			logged = offer.Version
			log.Warn("the server runs another version and self-update is off", "version", own, "server_version", offer.Version)
		}
		sleep(ctx, interval)
	}
}
