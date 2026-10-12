// Package identity works out who a runner is when it starts: the git
// working copy it runs in, the devcontainer (a UUID shared by every agent of
// the container), the instance (a UUIDv7 kept in the working copy, one live
// runner each) and the process (a UUIDv7 per start). Resolve composes them
// once at bootstrap.
package identity

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dor/pkg/contracts"
	"dor/pkg/gitremote"
)

// GitInfo is what git says about a directory. Root is empty and Repo nil
// when the directory is not inside a git repository.
type GitInfo struct {
	Root    string
	Cwd     string
	RelPath string
	Repo    *contracts.RepoInfo
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// DetectGit inspects dir: repository root, remotes (credentials removed),
// branch, commit and project name. A directory outside git is not an error.
func DetectGit(ctx context.Context, dir string) (GitInfo, error) {
	cwd, err := filepath.Abs(dir)
	if err != nil {
		return GitInfo{}, err
	}
	if real, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = real
	}
	info := GitInfo{Cwd: cwd}
	root, err := git(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil || root == "" {
		return info, nil
	}
	info.Root = root
	if rel, err := filepath.Rel(root, cwd); err == nil {
		info.RelPath = rel
	}
	repo := &contracts.RepoInfo{Remotes: []contracts.GitRemote{}}
	if out, err := git(ctx, root, "remote", "-v"); err == nil {
		repo.Remotes = parseRemotes(out)
	}
	if branch, err := git(ctx, root, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		repo.Branch = branch
	}
	if commit, err := git(ctx, root, "rev-parse", "HEAD"); err == nil {
		repo.Commit = commit
	}
	if pref := repo.Preferred(); pref != nil {
		repo.Key = gitremote.Key(pref.URL)
		repo.ProjectName = gitremote.ProjectName(pref.URL)
		if head, err := git(ctx, root, "symbolic-ref", "--short", "refs/remotes/"+pref.Name+"/HEAD"); err == nil {
			repo.DefaultBranch = strings.TrimPrefix(head, pref.Name+"/")
		}
	}
	if repo.ProjectName == "" {
		repo.ProjectName = filepath.Base(root)
	}
	info.Repo = repo
	return info, nil
}

// parseRemotes reads "git remote -v": one entry per remote (its fetch URL),
// in git's order, with credentials removed.
func parseRemotes(out string) []contracts.GitRemote {
	remotes := []contracts.GitRemote{}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || seen[fields[0]] {
			continue
		}
		if len(fields) >= 3 && fields[2] != "(fetch)" {
			continue
		}
		seen[fields[0]] = true
		remotes = append(remotes, contracts.GitRemote{Name: fields[0], URL: gitremote.Sanitize(fields[1])})
	}
	return remotes
}

// hostname never fails: an unknown host name is reported as "".
func hostname() string {
	h, _ := os.Hostname()
	return h
}
