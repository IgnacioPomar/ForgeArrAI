package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"dor/internal/uuid"
)

// EnvInstanceID asks for a given instance, like --instance.
const EnvInstanceID = "FORGEARRAI_INSTANCE_ID"

// StateDir is the per-working-copy directory of ForgeArrAI; it is added to
// .git/info/exclude.
const StateDir = ".forgearr"

// InstancesDir returns where the instances of a working copy live.
func InstancesDir(root string) string {
	return filepath.Join(root, StateDir, "instances")
}

// ErrInstanceLocked is returned when an explicitly requested instance already
// has a live runner.
var ErrInstanceLocked = errors.New("instance already has a live runner")

// InstanceFile is the content of <instance_id>.json. Role is an attribute of
// the instance, not its identity.
type InstanceFile struct {
	InstanceID string    `json:"instance_id"`
	Role       string    `json:"role,omitempty"`
	Label      string    `json:"label,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// LockHolder is written into <instance_id>.lock by the runner holding it, so
// that "runner whoami" and "runner instances" can show the live runner. It
// lives only while the lock is held.
type LockHolder struct {
	PID       int       `json:"pid"`
	RunnerID  string    `json:"runner_id,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// Instance is an instance whose lock this process holds.
type Instance struct {
	InstanceFile
	dir  string
	lock *os.File
}

// AcquireOptions selects the instance. ID (from --instance or
// FORGEARRAI_INSTANCE_ID) is used as given; empty reuses the oldest free
// instance or creates a new one. A non-empty Role is stored in the file.
type AcquireOptions struct {
	ID   string
	Role string
	Now  func() time.Time
}

// AcquireInstance resolves and locks the instance of this runner in the
// working copy at root. The lock (flock) is held until Release, so one
// instance has at most one live runner.
func AcquireInstance(ctx context.Context, root string, opts AcquireOptions) (*Instance, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	dir := InstancesDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	ensureExcluded(ctx, root)
	if opts.ID != "" {
		id := strings.ToLower(strings.TrimSpace(opts.ID))
		if !uuid.Valid(id) {
			return nil, fmt.Errorf("invalid instance id %q: it must be a UUID", opts.ID)
		}
		lock, err := tryLock(dir, id)
		if err != nil {
			if errors.Is(err, ErrInstanceLocked) {
				return nil, fmt.Errorf("instance %s: %w (stop that runner or start without --instance)", id, err)
			}
			return nil, err
		}
		return open(dir, id, lock, opts)
	}
	ids, err := instanceIDs(dir)
	if err != nil {
		return nil, err
	}
	// UUIDv7 sort by creation time: the oldest free instance wins.
	for _, id := range ids {
		lock, err := tryLock(dir, id)
		if errors.Is(err, ErrInstanceLocked) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return open(dir, id, lock, opts)
	}
	id := uuid.NewV7()
	lock, err := tryLock(dir, id)
	if err != nil {
		return nil, err
	}
	return open(dir, id, lock, opts)
}

// open loads (or creates) the file of a locked instance and applies the role.
func open(dir, id string, lock *os.File, opts AcquireOptions) (*Instance, error) {
	inst := &Instance{dir: dir, lock: lock}
	f, err := readInstance(dir, id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		f = InstanceFile{InstanceID: id, Role: opts.Role, CreatedAt: opts.Now().UTC()}
		if err := writeInstance(dir, f); err != nil {
			_ = inst.Release()
			return nil, err
		}
	case err != nil:
		_ = inst.Release()
		return nil, err
	case opts.Role != "" && opts.Role != f.Role:
		f.Role = opts.Role
		if err := writeInstance(dir, f); err != nil {
			_ = inst.Release()
			return nil, err
		}
	}
	inst.InstanceFile = f
	return inst, nil
}

// SetHolder records the live runner in the lock file.
func (i *Instance) SetHolder(h LockHolder) error {
	if i.lock == nil {
		return errors.New("instance not locked")
	}
	b, _ := json.Marshal(h)
	if err := i.lock.Truncate(0); err != nil {
		return err
	}
	_, err := i.lock.WriteAt(append(b, '\n'), 0)
	return err
}

// Release frees the instance for other runners.
func (i *Instance) Release() error {
	if i.lock == nil {
		return nil
	}
	_ = i.lock.Truncate(0)
	err := syscall.Flock(int(i.lock.Fd()), syscall.LOCK_UN)
	if cerr := i.lock.Close(); err == nil {
		err = cerr
	}
	i.lock = nil
	return err
}

// Forget releases the instance and deletes its files: used when the server
// reports that the same instance id is alive elsewhere (a copied
// working copy).
func (i *Instance) Forget() error {
	err := i.Release()
	for _, p := range []string{jsonPath(i.dir, i.InstanceID), lockPath(i.dir, i.InstanceID)} {
		if rerr := os.Remove(p); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) && err == nil {
			err = rerr
		}
	}
	return err
}

// InstanceState is an instance of a working copy as seen by "runner
// instances". Holder is set when a live runner holds its lock.
type InstanceState struct {
	InstanceFile
	Locked bool        `json:"locked"`
	Holder *LockHolder `json:"holder,omitempty"`
}

// ListInstances returns the instances of the working copy at root, oldest
// first, with their lock state. It does not create anything.
func ListInstances(root string) ([]InstanceState, error) {
	dir := InstancesDir(root)
	ids, err := instanceIDs(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []InstanceState
	for _, id := range ids {
		f, err := readInstance(dir, id)
		if err != nil {
			return nil, err
		}
		st := InstanceState{InstanceFile: f}
		st.Locked, st.Holder = probeLock(dir, id)
		out = append(out, st)
	}
	return out, nil
}

func jsonPath(dir, id string) string { return filepath.Join(dir, id+".json") }
func lockPath(dir, id string) string { return filepath.Join(dir, id+".lock") }

// instanceIDs lists the instance files, sorted (UUIDv7: by creation time).
func instanceIDs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && !e.IsDir() && uuid.Valid(id) {
			ids = append(ids, strings.ToLower(id))
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func readInstance(dir, id string) (InstanceFile, error) {
	b, err := os.ReadFile(jsonPath(dir, id))
	if err != nil {
		return InstanceFile{}, err
	}
	var f InstanceFile
	if err := json.Unmarshal(b, &f); err != nil {
		return InstanceFile{}, fmt.Errorf("instance %s: %w", id, err)
	}
	f.InstanceID = id
	return f, nil
}

// writeInstance replaces the file atomically (temporary file + rename).
func writeInstance(dir string, f InstanceFile) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".instance-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), jsonPath(dir, f.InstanceID))
}

// tryLock takes the exclusive flock of an instance without waiting.
func tryLock(dir, id string) (*os.File, error) {
	f, err := os.OpenFile(lockPath(dir, id), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrInstanceLocked
		}
		return nil, err
	}
	return f, nil
}

// probeLock reports whether a live runner holds the lock and, if it wrote
// one, who it is.
func probeLock(dir, id string) (bool, *LockHolder) {
	f, err := os.Open(lockPath(dir, id))
	if err != nil {
		return false, nil
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return false, nil
	}
	b, _ := os.ReadFile(lockPath(dir, id))
	var h LockHolder
	if json.Unmarshal(b, &h) != nil {
		return true, nil
	}
	return true, &h
}

// ensureExcluded adds .forgearr/ to the info/exclude of the repository, so
// the instances never show up as untracked files. Best effort.
func ensureExcluded(ctx context.Context, root string) {
	p, err := git(ctx, root, "rev-parse", "--git-path", "info/exclude")
	if err != nil || p == "" {
		return
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	const line = "/" + StateDir + "/"
	b, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	for _, l := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(l); t == line || t == StateDir || t == StateDir+"/" || t == "/"+StateDir {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	prefix := ""
	if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
		prefix = "\n"
	}
	_, _ = f.WriteString(prefix + line + "\n")
}
