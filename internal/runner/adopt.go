package runner

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// shaPattern is how a person names a commit: a hexadecimal prefix or a whole sha.
var shaPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// runIntegrationAdopt adopts the merge a person resolved by hand and pushed
// (see IntegrationAdoptSpec), without AI: it verifies the commit and, only if
// it holds, puts the candidate branch on it. A commit that does not pass is
// rejected with the reason and nothing moves, so that the person pushes
// another. Only an action that cannot be run as it was asked (an invalid spec,
// a repository it cannot read) is a failure.
func (w *Worker) runIntegrationAdopt(ctx context.Context, action *contracts.RunnerAction, log *slog.Logger) (contracts.IntegrationAdoptOutput, error) {
	spec, ws := action.IntegrationAdopt, action.Workspace
	out := contracts.IntegrationAdoptOutput{}
	if err := checkAdoptSpec(spec, ws); err != nil {
		return out, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return out, workspaceError(err)
	}
	a := adoption{repo: repo, executionID: action.ExecutionID, spec: spec, dir: integrationDir(w.cfg.Workdir, action.ExecutionID, spec.OperationID)}
	out, err = a.adopt(ctx)
	if err != nil {
		return out, workspaceError(err)
	}
	for _, warning := range out.Warnings {
		log.Warn("the adoption of the resolution left something behind", "operation", spec.OperationID, "warning", warning)
	}
	w.hub.Line(PanelTools, integrationAdoptLine(spec, out))
	return out, nil
}

// checkAdoptSpec rejects an integration_adopt action that lacks what it needs.
func checkAdoptSpec(spec *contracts.IntegrationAdoptSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("integration_adopt without its spec")
	case ws == nil:
		return unsupported("integration_adopt without a workspace")
	case spec.OperationID == "" || spec.StoryTip == "" || spec.TargetTip == "":
		return unsupported("integration_adopt without operation or tips")
	case gitname.IntegrationRef(spec.OperationID) == "" || spec.CandidateRef != gitname.IntegrationRef(spec.OperationID):
		return unsupported("the candidate ref %q is not the one of the operation %q", spec.CandidateRef, spec.OperationID)
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.Target) || spec.Target == "HEAD":
		return unsupported("integration_adopt with an invalid story branch %q or target %q", spec.StoryBranch, spec.Target)
	}
	return nil
}

// adoption is one integration_adopt action on repo; dir is where the
// worktrees of the operation live (integrationDir).
type adoption struct {
	repo, executionID string
	spec              *contracts.IntegrationAdoptSpec
	dir               string
}

// reject is the outcome of a commit that cannot be the candidate.
func (a adoption) reject(out contracts.IntegrationAdoptOutput, reason, diagnostics string) contracts.IntegrationAdoptOutput {
	out.Outcome, out.Reason, out.Diagnostics = contracts.OutcomeResolutionRejected, reason, tail(strings.TrimSpace(diagnostics), 8192)
	out.Candidate, out.CandidateTree = "", ""
	return out
}

// adopt verifies the commit of the person and moves the candidate branch to it.
func (a adoption) adopt(ctx context.Context) (contracts.IntegrationAdoptOutput, error) {
	spec := a.spec
	out := contracts.IntegrationAdoptOutput{}
	var tips [2]string
	for i, sha := range []string{spec.TargetTip, spec.StoryTip} {
		full, err := git(ctx, a.repo, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
		if err != nil {
			return out, &deliveryError{"adopt_invalid", fmt.Sprintf("the commit %s of the integration %s is not in %s", sha, spec.OperationID, a.repo)}
		}
		tips[i] = full
	}
	targetTip, storyTip := tips[0], tips[1]
	out.TargetTip, out.StoryTip = targetTip, storyTip

	branch := strings.TrimPrefix(strings.TrimSpace(spec.Branch), "refs/heads/")
	if !gitname.Valid(branch) || strings.HasPrefix(branch, "-") {
		return a.reject(out, fmt.Sprintf("%q no es un nombre de rama: da la rama donde empujaste la resolución", spec.Branch), ""), nil
	}
	if !shaPattern.MatchString(strings.TrimSpace(spec.Commit)) {
		return a.reject(out, fmt.Sprintf("%q no es un sha de commit", spec.Commit), ""), nil
	}
	tip, note := a.branchTip(ctx, branch)
	if tip == "" {
		return a.reject(out, fmt.Sprintf("la rama %s no se encontró en el repositorio de la plataforma: empújala y vuelve a adoptar", branch), note), nil
	}
	commit, err := git(ctx, a.repo, "rev-parse", "--verify", "--quiet", strings.TrimSpace(spec.Commit)+"^{commit}")
	if err != nil {
		return a.reject(out, fmt.Sprintf("el commit %s no está en la rama %s (¿lo empujaste?)", spec.Commit, branch), err.Error()), nil
	}
	if _, err := git(ctx, a.repo, "merge-base", "--is-ancestor", commit, tip); err != nil {
		return a.reject(out, fmt.Sprintf("el commit %s no está en la rama %s, que está en %s", short(commit), branch, short(tip)), ""), nil
	}
	parents, err := git(ctx, a.repo, "rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return out, err
	}
	if want := strings.Join([]string{commit, targetTip, storyTip}, " "); parents != want {
		return a.reject(out, fmt.Sprintf("el commit %s no es el merge de %s (%s) y la historia (%s): sus padres son %q; haz `git merge --no-ff` de la historia sobre el destino y resuelve ahí los conflictos",
			short(commit), spec.Target, short(targetTip), short(storyTip), strings.TrimSpace(strings.TrimPrefix(parents, commit))), ""), nil
	}
	tree, err := treeOf(ctx, a.repo, commit)
	if err != nil {
		return out, err
	}
	if targetTree, err := treeOf(ctx, a.repo, targetTip); err == nil && targetTree == tree {
		return a.reject(out, fmt.Sprintf("la resolución deja el árbol de %s como estaba: descarta todo lo que añade la historia", spec.Target), ""), nil
	}
	if out.AutoMergeTree, err = autoMergeTree(ctx, a.repo, targetTip, storyTip); err != nil {
		return out, err
	}
	for _, k := range spec.Conflicts {
		out.Conflicted = append(out.Conflicted, k.Path)
	}
	changed, err := git(ctx, a.repo, "diff", "--name-only", "--no-renames", out.AutoMergeTree, tree)
	if err != nil {
		return out, err
	}
	for _, p := range strings.Split(changed, "\n") {
		if p == "" {
			continue
		}
		out.ChangedPaths = append(out.ChangedPaths, p)
		if !slices.Contains(out.Conflicted, p) {
			out.OutsidePaths = append(out.OutsidePaths, p)
		}
	}
	if marked := a.markers(ctx, commit, slices.Concat(out.Conflicted, out.ChangedPaths)); len(marked) > 0 {
		return a.reject(out, "quedan marcadores de conflicto en "+strings.Join(marked, ", ")+": resuélvelos, confirma y empuja de nuevo", ""), nil
	}

	cur, _ := git(ctx, a.repo, "rev-parse", "--verify", "--quiet", spec.CandidateRef)
	if cur != commit {
		if err := repointCandidateRef(ctx, a.repo, a.executionID, filepath.Join(a.dir, "candidate"), spec.CandidateRef, cur, commit, targetTip, storyTip); err != nil {
			return a.reject(out, "la rama candidata no se pudo llevar a la resolución de la persona", err.Error()), nil
		}
	}
	out.Outcome, out.Candidate, out.CandidateTree = contracts.OutcomeAdopted, commit, tree
	return out, nil
}

// branchTip is the tip of the branch the person pushed: after fetching it
// from the origin of the repository, when it has one, else the local branch
// (a person who works in the repository of the runner). note says what the
// fetch reported when it failed.
func (a adoption) branchTip(ctx context.Context, branch string) (tip, note string) {
	if _, err := git(ctx, a.repo, "remote", "get-url", "origin"); err == nil {
		mu, _ := cloneLocks.LoadOrStore(a.repo, &sync.Mutex{})
		mu.(*sync.Mutex).Lock()
		_, ferr := git(ctx, a.repo, "fetch", "--quiet", "origin", "refs/heads/"+branch)
		if ferr == nil {
			tip, _ = git(ctx, a.repo, "rev-parse", "--verify", "--quiet", "FETCH_HEAD^{commit}")
		} else {
			note = ferr.Error()
		}
		mu.(*sync.Mutex).Unlock()
		if tip != "" {
			return tip, ""
		}
	}
	tip, _ = git(ctx, a.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
	return tip, note
}

// markers are the paths, among paths, whose text in commit holds a conflict
// marker. A path that is gone, or binary, has none.
func (a adoption) markers(ctx context.Context, commit string, paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		content, err := git(ctx, a.repo, "show", commit+":"+p)
		if err != nil || strings.IndexByte(content[:min(len(content), 8000)], 0) >= 0 {
			continue
		}
		if hasConflictMarker(content) {
			out = append(out, p)
		}
	}
	return out
}

// integrationAdoptLine is the panel line of an integration_adopt action.
func integrationAdoptLine(spec *contracts.IntegrationAdoptSpec, out contracts.IntegrationAdoptOutput) string {
	if out.Outcome == contracts.OutcomeAdopted {
		return fmt.Sprintf("✔ resolución manual %s de %s adoptada como candidata de %s en %s (sin push)", short(out.Candidate), spec.Branch, spec.StoryBranch, spec.Target)
	}
	return fmt.Sprintf("✖ resolución manual %s de %s rechazada: %s", spec.Commit, spec.Branch, out.Reason)
}
