package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime"
	"strings"
	"time"

	"dor/internal/uuid"
	"dor/pkg/contracts"
)

// Identity is the identity of a runner process, composed once at bootstrap.
//
//	devcontainer  DevcontainerID   file in /etc or $HOME, shared by the container
//	working copy  WorkingCopyID    sha256(devcontainer_id + git root)
//	instance      Instance         <root>/.forgearr/instances/<uuidv7>.json, locked
//	process       RunnerID         new UUIDv7 on every start, memory only
type Identity struct {
	RunnerID     string
	Devcontainer DevcontainerID
	// WorkingCopyID derives from the devcontainer and the root.
	WorkingCopyID string
	Git           GitInfo
	Instance      *Instance
	Host          contracts.HostInfo
	StartedAt     time.Time
}

// Options configure Resolve. Empty fields take their defaults: the current
// directory, the default devcontainer paths, FORGEARRAI_INSTANCE_ID.
type Options struct {
	Dir          string
	InstanceID   string
	Role         string
	Version      string
	Devcontainer *DevcontainerPaths
}

// WorkingCopyID is sha256(devcontainer_id + absolute root), hex encoded.
func WorkingCopyID(devcontainerID, root string) string {
	sum := sha256.Sum256([]byte(devcontainerID + root))
	return hex.EncodeToString(sum[:])
}

// Root is the directory instances live in: the git root, or the working
// directory outside git.
func (g GitInfo) root() string {
	if g.Root != "" {
		return g.Root
	}
	return g.Cwd
}

// Resolve detects git, resolves the devcontainer UUID, locks an instance and
// generates the runner id. Close releases the instance.
func Resolve(ctx context.Context, opts Options) (*Identity, error) {
	if opts.Dir == "" {
		opts.Dir = "."
	}
	if opts.InstanceID == "" {
		opts.InstanceID = os.Getenv(EnvInstanceID)
	}
	paths := DefaultDevcontainerPaths()
	if opts.Devcontainer != nil {
		paths = *opts.Devcontainer
	}
	g, err := DetectGit(ctx, opts.Dir)
	if err != nil {
		return nil, err
	}
	dev, err := ResolveDevcontainer(paths)
	if err != nil {
		return nil, err
	}
	inst, err := AcquireInstance(ctx, g.root(), AcquireOptions{ID: opts.InstanceID, Role: opts.Role})
	if err != nil {
		return nil, err
	}
	id := &Identity{
		RunnerID:      uuid.NewV7(),
		Devcontainer:  dev,
		WorkingCopyID: WorkingCopyID(dev.ID, g.root()),
		Git:           g,
		Instance:      inst,
		Host:          contracts.HostInfo{Hostname: hostname(), OS: runtime.GOOS, RunnerVersion: opts.Version},
		StartedAt:     time.Now().UTC(),
	}
	if err := inst.SetHolder(LockHolder{PID: os.Getpid(), RunnerID: id.RunnerID, StartedAt: id.StartedAt}); err != nil {
		_ = inst.Release()
		return nil, err
	}
	return id, nil
}

// RenewInstance drops the current instance (its id is alive in another
// working copy) and takes a brand new one with the same role.
func (id *Identity) RenewInstance(ctx context.Context) error {
	role := id.Instance.Role
	if err := id.Instance.Forget(); err != nil {
		return err
	}
	inst, err := AcquireInstance(ctx, id.Git.root(), AcquireOptions{ID: uuid.NewV7(), Role: role})
	if err != nil {
		return err
	}
	id.Instance = inst
	return inst.SetHolder(LockHolder{PID: os.Getpid(), RunnerID: id.RunnerID, StartedAt: id.StartedAt})
}

// Close releases the instance lock.
func (id *Identity) Close() error { return id.Instance.Release() }

// Root is where the instances of this working copy live.
func (id *Identity) Root() string { return id.Git.root() }

// RegisterRequest is the body of the registration.
func (id *Identity) RegisterRequest() contracts.RegisterRunnerRequest {
	rel := id.Git.RelPath
	if rel == "" {
		rel = "."
	}
	return contracts.RegisterRunnerRequest{
		RunnerID:       id.RunnerID,
		Instance:       contracts.InstanceIdentity{ID: id.Instance.InstanceID, Role: id.Instance.Role},
		DevcontainerID: id.Devcontainer.ID,
		WorkingCopy:    contracts.WorkingCopyIdentity{ID: id.WorkingCopyID, RootPath: id.Root(), Cwd: id.Git.Cwd, RelPath: rel},
		Repo:           id.Git.Repo,
		Host:           id.Host,
	}
}

// RefreshGit reads branch and commit again (they change while the runner
// lives); errors keep the previous values.
func (id *Identity) RefreshGit(ctx context.Context) (branch, commit string) {
	if id.Git.Repo == nil {
		return "", ""
	}
	if b, err := git(ctx, id.Git.Root, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		id.Git.Repo.Branch = strings.TrimSpace(b)
	}
	if c, err := git(ctx, id.Git.Root, "rev-parse", "HEAD"); err == nil {
		id.Git.Repo.Commit = strings.TrimSpace(c)
	}
	return id.Git.Repo.Branch, id.Git.Repo.Commit
}
