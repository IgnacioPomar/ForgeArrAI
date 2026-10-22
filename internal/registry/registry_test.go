package registry_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/registry"
	"dor/internal/space"
	"dor/internal/store/storetest"
	"dor/internal/uuid"
	"dor/pkg/contracts"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t      *testing.T
	ctx    context.Context
	clock  *clock
	reg    *registry.Service
	spaces *space.Service
}

func setup(t *testing.T) *env {
	pool := storetest.New(t)
	c := &clock{t: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)}
	return &env{t: t, ctx: context.Background(), clock: c,
		reg:    registry.New(pool, registry.Config{HeartbeatInterval: 30 * time.Second}, c.now, nil),
		spaces: space.New(pool, c.now, nil)}
}

func (e *env) space(name string, sourceURL string) contracts.SpaceDetail {
	e.t.Helper()
	d, err := e.spaces.Create(e.ctx, contracts.CreateSpaceRequest{Type: "project", Name: name})
	require.NoError(e.t, err)
	if sourceURL != "" {
		_, err := e.spaces.AddRepository(e.ctx, d.ID, contracts.AddRepositoryRequest{Role: "source", URL: sourceURL})
		require.NoError(e.t, err)
	}
	return d
}

// runner builds a registration of a new process; remote "" means no remote,
// and noRepo means outside git.
type runnerSpec struct {
	devcontainer, instance, workingCopy, remote string
	noRepo                                      bool
}

func (e *env) register(s runnerSpec) (contracts.RegisterRunnerRequest, contracts.RegisterRunnerResponse, error) {
	if s.devcontainer == "" {
		s.devcontainer = uuid.NewV7()
	}
	if s.instance == "" {
		s.instance = uuid.NewV7()
	}
	if s.workingCopy == "" {
		s.workingCopy = "wc-" + s.devcontainer
	}
	req := contracts.RegisterRunnerRequest{
		RunnerID: uuid.NewV7(), Instance: contracts.InstanceIdentity{ID: s.instance, Role: "planner"},
		DevcontainerID: s.devcontainer,
		WorkingCopy:    contracts.WorkingCopyIdentity{ID: s.workingCopy, RootPath: "/workspaces/foo", Cwd: "/workspaces/foo"},
		Host:           contracts.HostInfo{Hostname: "box", OS: "linux", RunnerVersion: "test"},
	}
	if !s.noRepo {
		req.Repo = &contracts.RepoInfo{Remotes: []contracts.GitRemote{}, Branch: "main", Commit: "abc123", ProjectName: "foo"}
		if s.remote != "" {
			req.Repo.Remotes = []contracts.GitRemote{{Name: "origin", URL: s.remote}}
		}
	}
	resp, err := e.reg.Register(e.ctx, req)
	return req, resp, err
}

func TestRegisterMatchedByRepository(t *testing.T) {
	e := setup(t)
	sp := e.space("Foo", "git@github.com:Org/Foo.git")
	// Same repository through another URL form, with a token to strip.
	_, resp, err := e.register(runnerSpec{remote: "https://user:ghp_token@github.com/org/foo"})
	require.NoError(t, err)
	assert.Equal(t, contracts.RegistrationMatched, resp.Status)
	require.NotNil(t, resp.Project)
	assert.Equal(t, sp.ID, resp.Project.ID)
	assert.Equal(t, 30, resp.HeartbeatIntervalS)

	list, err := e.reg.ProjectRunners(e.ctx, sp.ID)
	require.NoError(t, err)
	require.Len(t, list.Devcontainers, 1)
	inst := list.Devcontainers[0].WorkingCopies[0].Instances[0]
	assert.Equal(t, "planner", inst.Role)
	require.NotNil(t, inst.Runner.Repo)
	assert.Equal(t, "https://github.com/org/foo", inst.Runner.Repo.Remotes[0].URL, "credentials must not be stored")
}

func TestRegisterUnassignedThenAbsorb(t *testing.T) {
	e := setup(t)
	e.space("Has sources", "https://github.com/org/other.git")
	empty := e.space("Empty", "")
	req, resp, err := e.register(runnerSpec{remote: "git@github.com:org/foo.git"})
	require.NoError(t, err)
	assert.Equal(t, contracts.RegistrationUnassigned, resp.Status)
	assert.Nil(t, resp.Project)
	assert.Contains(t, resp.AbsorbableProjects, contracts.ProjectRef{ID: empty.ID, Name: "Empty"})
	for _, p := range resp.AbsorbableProjects {
		assert.NotEqual(t, "Has sources", p.Name)
	}

	un, err := e.reg.Runners(e.ctx, true)
	require.NoError(t, err)
	require.Len(t, un.Runners, 1)
	assert.Equal(t, req.RunnerID, un.Runners[0].ID)
	assert.Contains(t, un.AbsorbableProjects, contracts.ProjectRef{ID: empty.ID, Name: "Empty"})

	abs, err := e.reg.Absorb(e.ctx, empty.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID})
	require.NoError(t, err)
	require.NotNil(t, abs.SourceRepository)
	assert.Equal(t, "git@github.com:org/foo.git", abs.SourceRepository.URL)
	assert.True(t, abs.SourceRepository.IsPrimary)

	// The runner learns it on its next heartbeat.
	hb, err := e.reg.Heartbeat(e.ctx, req.RunnerID, contracts.RunnerPresenceRequest{Status: "idle"})
	require.NoError(t, err)
	assert.Equal(t, contracts.RegistrationMatched, hb.Status)
	require.NotNil(t, hb.Project)
	assert.Equal(t, empty.ID, hb.Project.ID)

	// A new runner of the same repository, elsewhere, matches by key.
	_, resp2, err := e.register(runnerSpec{remote: "https://github.com/Org/Foo"})
	require.NoError(t, err)
	assert.Equal(t, contracts.RegistrationMatched, resp2.Status)
	assert.Equal(t, empty.ID, resp2.Project.ID)

	list, err := e.reg.ProjectRunners(e.ctx, empty.ID)
	require.NoError(t, err)
	assert.Len(t, list.Devcontainers, 2)
	un, err = e.reg.Runners(e.ctx, true)
	require.NoError(t, err)
	assert.Empty(t, un.Runners)
}

func TestAbsorbConflicts(t *testing.T) {
	e := setup(t)
	withSources := e.space("With sources", "https://github.com/org/other.git")
	owner := e.space("Owner", "")
	empty := e.space("Empty", "")
	req, _, err := e.register(runnerSpec{remote: "git@github.com:org/foo.git"})
	require.NoError(t, err)

	_, err = e.reg.Absorb(e.ctx, withSources.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID})
	assert.ErrorIs(t, err, registry.ErrConflict, "the notebook already has a source repository")

	_, err = e.reg.Absorb(e.ctx, owner.ID, contracts.AbsorbRunnerRequest{InstanceID: req.Instance.ID})
	require.NoError(t, err)
	_, err = e.reg.Absorb(e.ctx, empty.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID})
	assert.ErrorIs(t, err, registry.ErrConflict, "the repository is the source of another notebook")

	_, err = e.reg.Absorb(e.ctx, empty.ID, contracts.AbsorbRunnerRequest{RunnerID: uuid.NewV7()})
	assert.ErrorIs(t, err, registry.ErrNotFound)
	_, err = e.reg.Absorb(e.ctx, uuid.NewV7(), contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID})
	assert.ErrorIs(t, err, registry.ErrNotFound)
}

func TestMatchedByBindingWithoutRemote(t *testing.T) {
	e := setup(t)
	empty := e.space("Empty", "")
	instance := uuid.NewV7()
	dev := uuid.NewV7()
	req, resp, err := e.register(runnerSpec{devcontainer: dev, instance: instance})
	require.NoError(t, err)
	assert.Equal(t, contracts.RegistrationUnassigned, resp.Status)

	abs, err := e.reg.Absorb(e.ctx, empty.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID})
	require.NoError(t, err)
	assert.Nil(t, abs.SourceRepository, "no remote: binding only")
	repos, err := e.spaces.Repositories(e.ctx, empty.ID)
	require.NoError(t, err)
	assert.Empty(t, repos)

	// The instance restarts (new process): matched by binding.
	_, resp, err = e.register(runnerSpec{devcontainer: dev, instance: instance})
	require.NoError(t, err)
	assert.Equal(t, contracts.RegistrationMatched, resp.Status)
	assert.Equal(t, empty.ID, resp.Project.ID)
	// Also outside git.
	_, resp, err = e.register(runnerSpec{devcontainer: dev, instance: instance, noRepo: true})
	require.NoError(t, err)
	assert.Equal(t, contracts.RegistrationMatched, resp.Status)
}

func TestOfflineAndDeregister(t *testing.T) {
	e := setup(t)
	sp := e.space("Foo", "https://github.com/org/foo")
	a, _, err := e.register(runnerSpec{remote: "https://github.com/org/foo"})
	require.NoError(t, err)
	b, _, err := e.register(runnerSpec{remote: "https://github.com/org/foo"})
	require.NoError(t, err)

	status := func() map[string]string {
		list, err := e.reg.ProjectRunners(e.ctx, sp.ID)
		require.NoError(t, err)
		out := map[string]string{}
		for _, d := range list.Devcontainers {
			for _, w := range d.WorkingCopies {
				for _, i := range w.Instances {
					out[i.Runner.ID] = i.Runner.Status
				}
			}
		}
		return out
	}
	assert.Equal(t, map[string]string{a.RunnerID: "idle", b.RunnerID: "idle"}, status())

	// b keeps beating, a misses three heartbeats.
	for range 3 {
		e.clock.advance(31 * time.Second)
		_, err := e.reg.Heartbeat(e.ctx, b.RunnerID, contracts.RunnerPresenceRequest{Status: "busy", Execution: "T-1"})
		require.NoError(t, err)
	}
	assert.Equal(t, map[string]string{a.RunnerID: "offline", b.RunnerID: "busy"}, status())

	require.NoError(t, e.reg.Deregister(e.ctx, b.RunnerID))
	assert.Equal(t, "offline", status()[b.RunnerID])
	_, err = e.reg.Heartbeat(e.ctx, b.RunnerID, contracts.RunnerPresenceRequest{})
	assert.ErrorIs(t, err, registry.ErrNotFound, "a deregistered runner registers again")
	assert.ErrorIs(t, e.reg.Deregister(e.ctx, uuid.NewV7()), registry.ErrNotFound)

	live, err := e.reg.Runners(e.ctx, false)
	require.NoError(t, err)
	assert.Empty(t, live.Runners)
}

func TestRestartReusesInstance(t *testing.T) {
	e := setup(t)
	sp := e.space("Foo", "https://github.com/org/foo")
	dev, inst := uuid.NewV7(), uuid.NewV7()
	first, _, err := e.register(runnerSpec{devcontainer: dev, instance: inst, remote: "https://github.com/org/foo"})
	require.NoError(t, err)
	second, _, err := e.register(runnerSpec{devcontainer: dev, instance: inst, remote: "https://github.com/org/foo"})
	require.NoError(t, err)
	assert.NotEqual(t, first.RunnerID, second.RunnerID)

	list, err := e.reg.ProjectRunners(e.ctx, sp.ID)
	require.NoError(t, err)
	require.Len(t, list.Devcontainers, 1)
	insts := list.Devcontainers[0].WorkingCopies[0].Instances
	require.Len(t, insts, 1, "one node per instance with its latest runner")
	assert.Equal(t, second.RunnerID, insts[0].Runner.ID)
	_, err = e.reg.Heartbeat(e.ctx, first.RunnerID, contracts.RunnerPresenceRequest{})
	assert.ErrorIs(t, err, registry.ErrNotFound, "the replaced process ended")
}

func TestInstanceCopiedToAnotherWorkingCopy(t *testing.T) {
	e := setup(t)
	inst := uuid.NewV7()
	_, _, err := e.register(runnerSpec{instance: inst, workingCopy: "wc-a"})
	require.NoError(t, err)
	_, _, err = e.register(runnerSpec{instance: inst, workingCopy: "wc-b"})
	assert.True(t, errors.Is(err, registry.ErrInstanceConflict), "got %v", err)

	// Once the original is offline (e.g. a rebuilt devcontainer that kept the
	// working copy), the instance moves.
	e.clock.advance(2 * time.Minute)
	_, _, err = e.register(runnerSpec{instance: inst, workingCopy: "wc-b"})
	require.NoError(t, err)
}

func TestRegisterValidation(t *testing.T) {
	e := setup(t)
	_, err := e.reg.Register(e.ctx, contracts.RegisterRunnerRequest{RunnerID: "x"})
	assert.ErrorIs(t, err, registry.ErrInvalid)
}

func TestAbsorbWithRole(t *testing.T) {
	e := setup(t)
	p := e.space("Project", "https://github.com/org/code.git")
	req, _, err := e.register(runnerSpec{remote: "git@github.com:org/manuals.git"})
	require.NoError(t, err)

	_, err = e.reg.Absorb(e.ctx, p.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID, Role: "bogus"})
	assert.ErrorIs(t, err, registry.ErrInvalid)

	// One primary repository per role: the source is taken, docs is free.
	_, err = e.reg.Absorb(e.ctx, p.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID})
	assert.ErrorIs(t, err, registry.ErrConflict)
	abs, err := e.reg.Absorb(e.ctx, p.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID, Role: "docs"})
	require.NoError(t, err)
	require.NotNil(t, abs.SourceRepository)
	assert.Equal(t, "docs", abs.SourceRepository.Role)
	assert.True(t, abs.SourceRepository.IsPrimary)

	hb, err := e.reg.Heartbeat(e.ctx, req.RunnerID, contracts.RunnerPresenceRequest{Status: "idle"})
	require.NoError(t, err)
	require.NotNil(t, hb.Project)
	assert.Equal(t, p.ID, hb.Project.ID)

	// The same repository again is idempotent: only the binding.
	again, err := e.reg.Absorb(e.ctx, p.ID, contracts.AbsorbRunnerRequest{RunnerID: req.RunnerID, Role: "docs"})
	require.NoError(t, err)
	assert.Nil(t, again.SourceRepository)
	repos, err := e.spaces.Repositories(e.ctx, p.ID)
	require.NoError(t, err)
	assert.Len(t, repos, 2)

	// Another repository cannot take the docs role.
	other, _, err := e.register(runnerSpec{remote: "git@github.com:org/other-manuals.git"})
	require.NoError(t, err)
	_, err = e.reg.Absorb(e.ctx, p.ID, contracts.AbsorbRunnerRequest{RunnerID: other.RunnerID, Role: "docs"})
	assert.ErrorIs(t, err, registry.ErrConflict)
}
