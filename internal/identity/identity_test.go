package identity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dor/internal/uuid"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	run(t, dir, "git", "init", "-q", "-b", "main")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

func TestDetectGit(t *testing.T) {
	dir := newRepo(t)
	run(t, dir, "git", "remote", "add", "upstream", "git@github.com:Other/Fork.git")
	run(t, dir, "git", "remote", "add", "origin", "https://user:ghp_secret@github.com/Org/Foo.git")
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	g, err := DetectGit(context.Background(), sub)
	if err != nil {
		t.Fatal(err)
	}
	if g.Root != dir || g.Cwd != sub || g.RelPath != "sub" {
		t.Fatalf("root/cwd/rel = %q %q %q", g.Root, g.Cwd, g.RelPath)
	}
	r := g.Repo
	if r == nil || r.Key != "github.com/org/foo" || r.ProjectName != "Foo" || r.Branch != "main" || len(r.Commit) != 40 {
		t.Fatalf("repo = %+v", r)
	}
	if len(r.Remotes) != 2 {
		t.Fatalf("remotes = %+v", r.Remotes)
	}
	for _, rem := range r.Remotes {
		if strings.Contains(rem.URL, "secret") {
			t.Fatalf("credential leaked: %+v", rem)
		}
	}
}

func TestDetectGitWithoutRemoteOrRepo(t *testing.T) {
	dir := newRepo(t)
	g, err := DetectGit(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if g.Repo == nil || g.Repo.Key != "" || g.Repo.ProjectName != filepath.Base(dir) {
		t.Fatalf("repo = %+v", g.Repo)
	}
	plain := t.TempDir()
	g, err = DetectGit(context.Background(), plain)
	if err != nil {
		t.Fatal(err)
	}
	if g.Root != "" || g.Repo != nil {
		t.Fatalf("outside git: %+v", g)
	}
}

func TestDevcontainerEnvOverride(t *testing.T) {
	id := uuid.NewV7()
	got, err := ResolveDevcontainer(DevcontainerPaths{Env: id, System: "/nonexistent/x", Home: "/nonexistent/y"})
	if err != nil || got.ID != id || got.Source != SourceEnv {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := ResolveDevcontainer(DevcontainerPaths{Env: "nope"}); err == nil {
		t.Fatal("invalid env accepted")
	}
}

func TestDevcontainerSystemWritable(t *testing.T) {
	base := t.TempDir()
	p := DevcontainerPaths{System: filepath.Join(base, "etc", "forgearrai", "devcontainer.uuid"), Home: filepath.Join(base, "home", "devcontainer.uuid")}
	got, err := ResolveDevcontainer(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != SourceCreated || got.Path != p.System || !uuid.IsV7(got.ID) {
		t.Fatalf("got %+v", got)
	}
	st, err := os.Stat(p.System)
	if err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("system file: %v %v", st, err)
	}
	if _, err := os.Stat(p.Home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("home file created too")
	}
	again, err := ResolveDevcontainer(p)
	if err != nil || again.ID != got.ID || again.Source != SourceSystem {
		t.Fatalf("second resolution %+v, %v", again, err)
	}
}

func TestDevcontainerSystemNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	base := t.TempDir()
	etc := filepath.Join(base, "etc")
	if err := os.Mkdir(etc, 0o555); err != nil {
		t.Fatal(err)
	}
	p := DevcontainerPaths{System: filepath.Join(etc, "forgearrai", "devcontainer.uuid"), Home: filepath.Join(base, "home", ".forgearrai", "devcontainer.uuid")}
	got, err := ResolveDevcontainer(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != p.Home || got.Source != SourceCreated {
		t.Fatalf("got %+v", got)
	}
	st, err := os.Stat(p.Home)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("home file: %v %v", st, err)
	}
	again, err := ResolveDevcontainer(p)
	if err != nil || again.ID != got.ID || again.Source != SourceHome {
		t.Fatalf("second resolution %+v, %v", again, err)
	}
}

func TestDevcontainerExisting(t *testing.T) {
	base := t.TempDir()
	sys := filepath.Join(base, "devcontainer.uuid")
	home := filepath.Join(base, "home.uuid")
	want := uuid.NewV7()
	if err := os.WriteFile(sys, []byte(want+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home, []byte(uuid.NewV7()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveDevcontainer(DevcontainerPaths{System: sys, Home: home})
	if err != nil || got.ID != want || got.Source != SourceSystem {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := os.WriteFile(sys, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveDevcontainer(DevcontainerPaths{System: sys, Home: home}); err == nil {
		t.Fatal("a corrupt file must not be replaced silently")
	}
}

// Many agents starting at once agree on one devcontainer id: goroutines in
// this process and separate processes.
func TestDevcontainerConcurrent(t *testing.T) {
	base := t.TempDir()
	p := DevcontainerPaths{System: filepath.Join(base, "etc", "devcontainer.uuid"), Home: filepath.Join(base, "home", "devcontainer.uuid")}
	const n = 16
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := ResolveDevcontainer(p)
			if err != nil {
				t.Error(err)
			}
			ids[i] = got.ID
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] || !uuid.IsV7(id) {
			t.Fatalf("ids differ: %v", ids)
		}
	}

	p2 := filepath.Join(t.TempDir(), "proc", "devcontainer.uuid")
	cmds := make([]*exec.Cmd, 6)
	outs := make([]strings.Builder, len(cmds))
	for i := range cmds {
		cmds[i] = exec.Command(os.Args[0], "-test.run=^TestHelperResolveDevcontainer$")
		cmds[i].Env = append(os.Environ(), "IDENTITY_HELPER_PATH="+p2)
		cmds[i].Stdout = &outs[i]
		if err := cmds[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	var procIDs []string
	for i, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
		line := ""
		for _, l := range strings.Split(outs[i].String(), "\n") {
			if v, ok := strings.CutPrefix(l, "ID="); ok {
				line = v
			}
		}
		procIDs = append(procIDs, line)
	}
	for _, id := range procIDs {
		if id == "" || id != procIDs[0] {
			t.Fatalf("processes disagree: %v", procIDs)
		}
	}
}

func TestHelperResolveDevcontainer(t *testing.T) {
	p := os.Getenv("IDENTITY_HELPER_PATH")
	if p == "" {
		t.Skip("helper")
	}
	got, err := ResolveDevcontainer(DevcontainerPaths{System: p})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("ID=" + got.ID)
}

func TestInstances(t *testing.T) {
	ctx := context.Background()
	root := newRepo(t)

	a, err := AcquireInstance(ctx, root, AcquireOptions{Role: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	if !uuid.IsV7(a.InstanceID) || a.Role != "planner" {
		t.Fatalf("a = %+v", a.InstanceFile)
	}
	// a holds its lock: the next runner gets a new instance.
	b, err := AcquireInstance(ctx, root, AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if b.InstanceID == a.InstanceID || !uuid.IsV7(b.InstanceID) {
		t.Fatalf("b = %s, a = %s", b.InstanceID, a.InstanceID)
	}
	// Asking explicitly for a locked instance fails.
	if _, err := AcquireInstance(ctx, root, AcquireOptions{ID: a.InstanceID}); !errors.Is(err, ErrInstanceLocked) {
		t.Fatalf("explicit locked instance: %v", err)
	}
	if _, err := AcquireInstance(ctx, root, AcquireOptions{ID: "not-a-uuid"}); err == nil {
		t.Fatal("invalid id accepted")
	}
	if err := a.SetHolder(LockHolder{PID: 1, RunnerID: "r-a"}); err != nil {
		t.Fatal(err)
	}
	states, err := ListInstances(root)
	if err != nil || len(states) != 2 || !states[0].Locked || states[0].Holder == nil || states[0].Holder.RunnerID != "r-a" {
		t.Fatalf("states = %+v, %v", states, err)
	}
	// Restarting a: the oldest free instance is reused, role kept.
	if err := a.Release(); err != nil {
		t.Fatal(err)
	}
	states, _ = ListInstances(root)
	if states[0].Locked || !states[1].Locked {
		t.Fatalf("states after release = %+v", states)
	}
	a2, err := AcquireInstance(ctx, root, AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if a2.InstanceID != a.InstanceID || a2.Role != "planner" {
		t.Fatalf("a2 = %+v, want %s", a2.InstanceFile, a.InstanceID)
	}
	// An explicit unknown id is created.
	want := uuid.NewV7()
	c, err := AcquireInstance(ctx, root, AcquireOptions{ID: strings.ToUpper(want), Role: "reviewer"})
	if err != nil || c.InstanceID != want || c.Role != "reviewer" {
		t.Fatalf("c = %+v, %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(InstancesDir(root), want+".json")); err != nil {
		t.Fatal(err)
	}
	// .forgearr/ is excluded from git.
	if out := run(t, root, "git", "status", "--porcelain"); out != "" {
		t.Fatalf("git status not clean: %q", out)
	}
	for _, i := range []*Instance{a2, b, c} {
		_ = i.Release()
	}
}

func TestResolve(t *testing.T) {
	ctx := context.Background()
	root := newRepo(t)
	run(t, root, "git", "remote", "add", "origin", "git@github.com:org/foo.git")
	paths := &DevcontainerPaths{System: filepath.Join(t.TempDir(), "devcontainer.uuid")}
	one, err := Resolve(ctx, Options{Dir: root, Devcontainer: paths, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := Resolve(ctx, Options{Dir: root, Devcontainer: paths})
	if err != nil {
		t.Fatal(err)
	}
	if one.Devcontainer.ID != two.Devcontainer.ID || one.WorkingCopyID != two.WorkingCopyID {
		t.Fatal("same container and working copy expected")
	}
	if one.Instance.InstanceID == two.Instance.InstanceID || one.RunnerID == two.RunnerID {
		t.Fatal("distinct instance and runner expected")
	}
	if !uuid.IsV7(one.RunnerID) || !uuid.IsV7(one.Devcontainer.ID) || !uuid.IsV7(one.Instance.InstanceID) {
		t.Fatal("ids must be UUIDv7")
	}
	if one.WorkingCopyID != WorkingCopyID(one.Devcontainer.ID, root) || len(one.WorkingCopyID) != 64 {
		t.Fatalf("working copy id %s", one.WorkingCopyID)
	}
	req := one.RegisterRequest()
	if req.Repo == nil || req.Repo.Key != "github.com/org/foo" || req.WorkingCopy.RootPath != root || req.Host.RunnerVersion != "test" {
		t.Fatalf("register request %+v", req)
	}
	// Restart one: same instance, new runner id.
	firstInstance, firstRunner := one.Instance.InstanceID, one.RunnerID
	_ = one.Close()
	again, err := Resolve(ctx, Options{Dir: root, Devcontainer: paths})
	if err != nil {
		t.Fatal(err)
	}
	if again.Instance.InstanceID != firstInstance || again.RunnerID == firstRunner {
		t.Fatalf("restart: instance %s runner %s", again.Instance.InstanceID, again.RunnerID)
	}
	// A conflict renews the instance and removes the copied one.
	if err := again.RenewInstance(ctx); err != nil {
		t.Fatal(err)
	}
	if again.Instance.InstanceID == firstInstance {
		t.Fatal("instance not renewed")
	}
	if _, err := os.Stat(filepath.Join(InstancesDir(root), firstInstance+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copied instance kept")
	}
	_ = again.Close()
	_ = two.Close()
}
