// Package registry keeps the runners known to the control plane
// (devcontainer → working copy → instance → process) and resolves the
// notebook ("project") each one works for: by the key of the notebook's
// primary source repository, or by the binding of its instance, set when a
// runner is absorbed by hand into a notebook without sources.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/uuid"
	"dor/pkg/contracts"
	"dor/pkg/gitremote"
)

var (
	ErrNotFound = errors.New("registry: not found")
	ErrInvalid  = errors.New("registry: invalid request")
	ErrConflict = errors.New("registry: conflict")
	// ErrInstanceConflict: the instance id is alive in another working copy
	// (a copied .forgearr/). The runner must take a new instance.
	ErrInstanceConflict = errors.New("registry: instance alive in another working copy")
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// Config of the registry. A runner is offline after MissedHeartbeats
// intervals without a heartbeat; project listings keep offline runners for
// Retention.
type Config struct {
	HeartbeatInterval time.Duration
	MissedHeartbeats  int
	Retention         time.Duration
}

func DefaultConfig() Config {
	return Config{HeartbeatInterval: 30 * time.Second, MissedHeartbeats: 3, Retention: 24 * time.Hour}
}

type Service struct {
	pool  *pgxpool.Pool
	cfg   Config
	clock func() time.Time
	log   *slog.Logger
}

func New(pool *pgxpool.Pool, cfg Config, clock func() time.Time, log *slog.Logger) *Service {
	def := DefaultConfig()
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = def.HeartbeatInterval
	}
	if cfg.MissedHeartbeats <= 0 {
		cfg.MissedHeartbeats = def.MissedHeartbeats
	}
	if cfg.Retention <= 0 {
		cfg.Retention = def.Retention
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{pool: pool, cfg: cfg, clock: clock, log: log}
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

// liveSince is the oldest heartbeat of a runner that is still online.
func (s *Service) liveSince(now time.Time) time.Time {
	return now.Add(-time.Duration(s.cfg.MissedHeartbeats) * s.cfg.HeartbeatInterval)
}

func (s *Service) intervalSeconds() int { return int(s.cfg.HeartbeatInterval / time.Second) }

func (s *Service) tx(ctx context.Context, fn func(q *db.Queries) error) error {
	return store.InTx(ctx, s.pool, fn)
}

func validUUID(id string) bool { return uuid.Valid(id) }

// cleanRepo removes credentials again (never trust the client with that)
// and normalizes the key.
func cleanRepo(r *contracts.RepoInfo) *contracts.RepoInfo {
	if r == nil {
		return nil
	}
	c := *r
	c.Remotes = make([]contracts.GitRemote, len(r.Remotes))
	for i, rem := range r.Remotes {
		c.Remotes[i] = contracts.GitRemote{Name: rem.Name, URL: gitremote.Sanitize(rem.URL)}
	}
	if pref := c.Preferred(); pref != nil {
		c.Key = gitremote.Key(pref.URL)
	} else {
		c.Key = ""
	}
	return &c
}

// Register records a runner process and resolves its project.
func (s *Service) Register(ctx context.Context, req contracts.RegisterRunnerRequest) (contracts.RegisterRunnerResponse, error) {
	var out contracts.RegisterRunnerResponse
	req.RunnerID = strings.ToLower(req.RunnerID)
	req.Instance.ID = strings.ToLower(req.Instance.ID)
	req.DevcontainerID = strings.ToLower(req.DevcontainerID)
	switch {
	case !validUUID(req.RunnerID):
		return out, invalidf("runner_id must be a UUID")
	case !validUUID(req.Instance.ID):
		return out, invalidf("instance.id must be a UUID")
	case !validUUID(req.DevcontainerID):
		return out, invalidf("devcontainer_id must be a UUID")
	case strings.TrimSpace(req.WorkingCopy.ID) == "":
		return out, invalidf("working_copy.id is required")
	}
	repo := cleanRepo(req.Repo)
	var repoKey *string
	var repoJSON json.RawMessage
	if repo != nil {
		repoJSON, _ = json.Marshal(repo)
		if repo.Key != "" {
			repoKey = &repo.Key
		}
	}
	var role *string
	if r := strings.TrimSpace(req.Instance.Role); r != "" {
		role = &r
	}
	now := s.now()
	err := s.tx(ctx, func(q *db.Queries) error {
		if err := q.UpsertDevcontainer(ctx, db.UpsertDevcontainerParams{ID: req.DevcontainerID, Now: now}); err != nil {
			return err
		}
		inst, err := q.GetRunnerInstanceForUpdate(ctx, req.Instance.ID)
		switch {
		case store.IsNoRows(err):
		case err != nil:
			return err
		case inst.WorkingCopyID != req.WorkingCopy.ID:
			live, err := q.LiveRunnerOfInstance(ctx, db.LiveRunnerOfInstanceParams{InstanceID: inst.ID, Since: s.liveSince(now)})
			if err == nil && live.ID != req.RunnerID {
				return ErrInstanceConflict
			}
			if err != nil && !store.IsNoRows(err) {
				return err
			}
		}
		if err := q.UpsertRunnerInstance(ctx, db.UpsertRunnerInstanceParams{
			ID: req.Instance.ID, DevcontainerID: req.DevcontainerID, WorkingCopyID: req.WorkingCopy.ID,
			RootPath: req.WorkingCopy.RootPath, Role: role, Now: now,
		}); err != nil {
			return err
		}
		project, err := resolve(ctx, q, repoKey, req.Instance.ID)
		if err != nil {
			return err
		}
		p := db.InsertRunnerProcessParams{
			ID: req.RunnerID, InstanceID: req.Instance.ID, RepoKey: repoKey, Repo: repoJSON,
			Cwd: req.WorkingCopy.Cwd, Hostname: req.Host.Hostname, Os: req.Host.OS, Version: req.Host.RunnerVersion, Now: now,
		}
		if repo != nil {
			p.Branch, p.Commit = repo.Branch, repo.Commit
		}
		if project != nil {
			p.ProjectID = &project.ID
		}
		if err := q.InsertRunnerProcess(ctx, p); err != nil {
			return err
		}
		// The instance lock allows one live runner: older processes ended.
		if err := q.EndInstanceRunners(ctx, db.EndInstanceRunnersParams{Now: &now, InstanceID: req.Instance.ID, KeepID: req.RunnerID}); err != nil {
			return err
		}
		out.Project = project
		out.Status = contracts.RegistrationMatched
		out.AbsorbableProjects = []contracts.ProjectRef{}
		if project == nil {
			out.Status = contracts.RegistrationUnassigned
			out.AbsorbableProjects, err = absorbable(ctx, q)
		}
		return err
	})
	out.HeartbeatIntervalS = s.intervalSeconds()
	return out, err
}

// resolve finds the project of a runner: the notebook whose primary source
// repository has the repository key (the oldest one if several share it),
// else the notebook the instance is bound to. nil when unassigned.
func resolve(ctx context.Context, q *db.Queries, repoKey *string, instanceID string) (*contracts.ProjectRef, error) {
	if repoKey != nil && *repoKey != "" {
		owner, err := keyOwner(ctx, q, *repoKey, "")
		if err != nil || owner != nil {
			return owner, err
		}
	}
	inst, err := q.GetRunnerInstance(ctx, instanceID)
	if store.IsNoRows(err) || (err == nil && inst.ProjectID == nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sp, err := q.GetSpace(ctx, *inst.ProjectID)
	if store.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &contracts.ProjectRef{ID: sp.ID, Name: sp.Name}, nil
}

// keyOwner returns the notebook (other than except) whose primary source
// repository has the key.
func keyOwner(ctx context.Context, q *db.Queries, key, except string) (*contracts.ProjectRef, error) {
	rows, err := q.PrimarySourceRepositories(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.SpaceID != except && gitremote.Key(r.Url) == key {
			return &contracts.ProjectRef{ID: r.SpaceID, Name: r.SpaceName}, nil
		}
	}
	return nil, nil
}

func absorbable(ctx context.Context, q *db.Queries) ([]contracts.ProjectRef, error) {
	rows, err := q.AbsorbableSpaces(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.ProjectRef, len(rows))
	for i, r := range rows {
		out[i] = contracts.ProjectRef{ID: r.ID, Name: r.Name}
	}
	return out, nil
}

// Heartbeat records that a runner is alive and returns its current project.
// A runner that deregistered or is unknown gets ErrNotFound and registers
// again.
func (s *Service) Heartbeat(ctx context.Context, runnerID string, req contracts.RunnerPresenceRequest) (contracts.RunnerPresenceResponse, error) {
	out := contracts.RunnerPresenceResponse{HeartbeatIntervalS: s.intervalSeconds()}
	if !validUUID(runnerID) {
		return out, ErrNotFound
	}
	activity := req.Status
	switch activity {
	case "":
		activity = contracts.RunnerIdle
	case contracts.RunnerIdle, contracts.RunnerBusy:
	default:
		return out, invalidf("status must be idle or busy")
	}
	now := s.now()
	err := s.tx(ctx, func(q *db.Queries) error {
		p, err := q.GetRunnerProcess(ctx, strings.ToLower(runnerID))
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if p.EndedAt != nil {
			return ErrNotFound
		}
		project, err := resolve(ctx, q, p.RepoKey, p.InstanceID)
		if err != nil {
			return err
		}
		var projectID *string
		if project != nil {
			projectID = &project.ID
		}
		_, err = q.TouchRunnerProcess(ctx, db.TouchRunnerProcessParams{
			ID: p.ID, Activity: activity, Task: req.Execution, Branch: req.Branch, Commit: req.Commit, ProjectID: projectID, Now: now,
		})
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		out.Project = project
		out.Changed = !sameID(p.ProjectID, projectID)
		out.Status = contracts.RegistrationMatched
		if project == nil {
			out.Status = contracts.RegistrationUnassigned
		}
		return err
	})
	return out, err
}

func sameID(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Deregister ends a runner process (SIGTERM/SIGINT of the runner).
func (s *Service) Deregister(ctx context.Context, runnerID string) error {
	if !validUUID(runnerID) {
		return ErrNotFound
	}
	now := s.now()
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetRunnerProcess(ctx, strings.ToLower(runnerID)); store.IsNoRows(err) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return q.EndRunnerProcess(ctx, db.EndRunnerProcessParams{Now: &now, ID: strings.ToLower(runnerID)})
	})
}

// Absorb binds a runner to a notebook without sources. The remote of the
// runner becomes the primary source repository of the notebook, unless the
// runner has no remote (then only the instance is bound). The notebook must
// have no source repository and the repository must not be the source of
// another notebook: both are ErrConflict.
func (s *Service) Absorb(ctx context.Context, spaceID string, req contracts.AbsorbRunnerRequest) (contracts.AbsorbRunnerResponse, error) {
	var out contracts.AbsorbRunnerResponse
	if !validUUID(spaceID) {
		return out, ErrNotFound
	}
	if req.RunnerID == "" && req.InstanceID == "" {
		return out, invalidf("runner_id or instance_id is required")
	}
	role := db.RepositoryRole(strings.ToLower(strings.TrimSpace(req.Role)))
	if role == "" {
		role = db.RepositoryRoleSource
	}
	if !slices.Contains(repositoryRoles, role) {
		return out, invalidf("unknown repository role %q", req.Role)
	}
	now := s.now()
	err := s.tx(ctx, func(q *db.Queries) error {
		if err := q.LockRepositoryKeys(ctx); err != nil {
			return err
		}
		sp, err := q.GetSpaceForUpdate(ctx, spaceID)
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		p, err := s.process(ctx, q, req)
		if err != nil {
			return err
		}
		repos, err := q.ListSpaceRepositories(ctx, spaceID)
		if err != nil {
			return err
		}
		out.Project = contracts.ProjectRef{ID: sp.ID, Name: sp.Name}
		out.InstanceID = p.InstanceID
		var repo *contracts.RepoInfo
		if len(p.Repo) > 0 && string(p.Repo) != "null" {
			if err := json.Unmarshal(p.Repo, &repo); err != nil {
				return err
			}
		}
		if pref := repo.Preferred(); pref != nil && p.RepoKey != nil && *p.RepoKey != "" {
			// A notebook holds one primary repository per role; the runner's
			// remote already being that repository is not a conflict.
			var held, same bool
			for _, r := range repos {
				if r.Role == role && r.IsPrimary {
					held, same = true, gitremote.Key(r.Url) == *p.RepoKey
				}
			}
			switch {
			case held && !same:
				return conflictf("the notebook %q already has a %s repository", sp.Name, role)
			case !held:
				if role == db.RepositoryRoleSource {
					owner, err := keyOwner(ctx, q, *p.RepoKey, spaceID)
					if err != nil {
						return err
					}
					if owner != nil {
						return conflictf("the repository %s is already the source of the notebook %q", *p.RepoKey, owner.Name)
					}
				}
				view, err := insertRepo(ctx, q, spaceID, role, pref.URL, repo.DefaultBranch)
				if err != nil {
					return err
				}
				out.SourceRepository = &view
			}
		}
		if err := q.SetRunnerInstanceProject(ctx, db.SetRunnerInstanceProjectParams{ProjectID: &sp.ID, Now: now, ID: p.InstanceID}); err != nil {
			return err
		}
		return q.SetInstanceRunnersProject(ctx, db.SetInstanceRunnersProjectParams{ProjectID: &sp.ID, InstanceID: p.InstanceID})
	})
	return out, err
}

// process finds the runner process named by an absorption: the process
// itself, or the latest one of the instance.
func (s *Service) process(ctx context.Context, q *db.Queries, req contracts.AbsorbRunnerRequest) (db.RunnerProcess, error) {
	var p db.RunnerProcess
	var err error
	switch {
	case req.RunnerID != "":
		if !validUUID(req.RunnerID) {
			return p, ErrNotFound
		}
		p, err = q.GetRunnerProcess(ctx, strings.ToLower(req.RunnerID))
	default:
		if !validUUID(req.InstanceID) {
			return p, ErrNotFound
		}
		p, err = q.LatestRunnerOfInstance(ctx, strings.ToLower(req.InstanceID))
	}
	if store.IsNoRows(err) {
		return p, ErrNotFound
	}
	return p, err
}

// insertRepo adds the (already sanitized) remote as the primary
// repository of the notebook. A local path becomes a file:// URL.
func insertRepo(ctx context.Context, q *db.Queries, spaceID string, role db.RepositoryRole, rawURL, branch string) (contracts.SpaceRepositoryView, error) {
	u := gitremote.Sanitize(rawURL)
	if filepath.IsAbs(u) {
		u = "file://" + u
	}
	if err := space.CheckRepositoryURL(u); err != nil {
		return contracts.SpaceRepositoryView{}, invalidf("the remote of the runner cannot be a source repository: %v", err)
	}
	if branch == "" || strings.ContainsAny(branch, " \t~^:?*[\\") || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") {
		branch = "main"
	}
	r := db.InsertSpaceRepositoryParams{ID: uuid.NewV7(), SpaceID: spaceID, Role: role, Url: u, DefaultBranch: branch, IsPrimary: true}
	if err := q.InsertSpaceRepository(ctx, r); err != nil {
		return contracts.SpaceRepositoryView{}, err
	}
	return contracts.SpaceRepositoryView{ID: r.ID, SpaceID: spaceID, Role: string(r.Role), URL: u, DefaultBranch: branch, IsPrimary: true}, nil
}

// ProjectRunners returns the runners of a notebook as a tree devcontainer →
// working copy → instance → latest runner, including runners that went
// offline within the retention period.
func (s *Service) ProjectRunners(ctx context.Context, spaceID string) (contracts.ProjectRunners, error) {
	out := contracts.ProjectRunners{Devcontainers: []contracts.DevcontainerNode{}}
	if !validUUID(spaceID) {
		return out, ErrNotFound
	}
	now := s.now()
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		sp, err := q.GetSpace(ctx, spaceID)
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out.Project = contracts.ProjectRef{ID: sp.ID, Name: sp.Name}
		since := now.Add(-s.cfg.Retention)
		rows, err := q.ListRunnerProcesses(ctx, db.ListRunnerProcessesParams{ProjectID: &sp.ID, Since: &since})
		if err != nil {
			return err
		}
		for _, r := range rows {
			v := s.view(r, now)
			v.Project = &out.Project
			out.Devcontainers = addToTree(out.Devcontainers, r, v)
		}
		return nil
	})
	return out, err
}

func addToTree(tree []contracts.DevcontainerNode, r db.ListRunnerProcessesRow, v contracts.RunnerProcessView) []contracts.DevcontainerNode {
	// Rows come ordered by devcontainer, working copy and instance.
	if n := len(tree); n == 0 || tree[n-1].ID != r.DevcontainerID {
		tree = append(tree, contracts.DevcontainerNode{ID: r.DevcontainerID})
	}
	dc := &tree[len(tree)-1]
	if n := len(dc.WorkingCopies); n == 0 || dc.WorkingCopies[n-1].ID != r.WorkingCopyID {
		dc.WorkingCopies = append(dc.WorkingCopies, contracts.WorkingCopyNode{ID: r.WorkingCopyID, RootPath: r.RootPath, Hostname: r.Hostname})
	}
	wc := &dc.WorkingCopies[len(dc.WorkingCopies)-1]
	wc.Instances = append(wc.Instances, contracts.InstanceNode{ID: r.InstanceID, Role: deref(r.Role), Runner: v})
	return tree
}

// Runners lists the online runners, only the unassigned ones if asked
// (with the notebooks they can be absorbed into).
func (s *Service) Runners(ctx context.Context, unassigned bool) (contracts.RunnerList, error) {
	out := contracts.RunnerList{Runners: []contracts.RunnerProcessView{}}
	now := s.now()
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		since := s.liveSince(now)
		rows, err := q.ListRunnerProcesses(ctx, db.ListRunnerProcessesParams{Unassigned: unassigned, Since: &since})
		if err != nil {
			return err
		}
		names := map[string]string{}
		for _, r := range rows {
			v := s.view(r, now)
			if v.Status == contracts.RunnerOffline {
				continue
			}
			if r.ProjectID != nil {
				name, ok := names[*r.ProjectID]
				if !ok {
					if sp, err := q.GetSpace(ctx, *r.ProjectID); err == nil {
						name = sp.Name
					}
					names[*r.ProjectID] = name
				}
				v.Project = &contracts.ProjectRef{ID: *r.ProjectID, Name: name}
			}
			out.Runners = append(out.Runners, v)
		}
		if unassigned {
			out.AbsorbableProjects, err = absorbable(ctx, q)
		}
		return err
	})
	return out, err
}

// view builds the listing of a process; offline is derived from ended_at
// and the last heartbeat.
func (s *Service) view(r db.ListRunnerProcessesRow, now time.Time) contracts.RunnerProcessView {
	v := contracts.RunnerProcessView{
		ID: r.ID, InstanceID: r.InstanceID, Role: deref(r.Role), DevcontainerID: r.DevcontainerID,
		WorkingCopyID: r.WorkingCopyID, RootPath: r.RootPath, Cwd: r.Cwd, Status: r.Activity, Execution: r.Task,
		Branch: r.Branch, Commit: r.Commit, Hostname: r.Hostname, Version: r.Version,
		StartedAt: r.StartedAt, LastHeartbeatAt: r.LastHeartbeatAt, EndedAt: r.EndedAt,
	}
	if len(r.Repo) > 0 && string(r.Repo) != "null" {
		var repo contracts.RepoInfo
		if json.Unmarshal(r.Repo, &repo) == nil {
			v.Repo = &repo
		}
	}
	if r.EndedAt != nil || r.LastHeartbeatAt.Before(s.liveSince(now)) {
		v.Status = contracts.RunnerOffline
	}
	return v
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// repositoryRoles are the roles a notebook repository can take.
var repositoryRoles = []db.RepositoryRole{
	db.RepositoryRoleSource, db.RepositoryRoleDocs, db.RepositoryRoleSpecs,
	db.RepositoryRoleInfra, db.RepositoryRoleDesign, db.RepositoryRoleOther,
}
