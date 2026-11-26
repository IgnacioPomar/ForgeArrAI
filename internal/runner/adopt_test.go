package runner

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/pkg/contracts"
)

const conflictText = "<<<<<<< ours\nmain\n=======\nidea\n>>>>>>> theirs\n"

// aPerson is a person with a copy of their own of the repository, where they
// merge the idea into the target and push what they resolved to the origin.
type aPerson struct {
	t    *testing.T
	i    readyStory
	prep contracts.IntegrationPrepareOutput
	dir  string
}

func newPerson(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) aPerson {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ana")
	mustGit(t, filepath.Dir(dir), "clone", "-q", i.r.clone, dir)
	return aPerson{t: t, i: i, prep: prep, dir: dir}
}

// merges starts git merge --no-ff of the idea tip into the target tip on a
// branch of their own; the merge stops on the conflict of a.txt.
func (p aPerson) merges(branch string) {
	mustGit(p.t, p.dir, "checkout", "-q", "-b", branch, p.prep.TargetTip)
	_, _ = git(context.Background(), p.dir, "merge", "--no-ff", "--no-commit", p.prep.StoryTip)
}

// commits confirms what is in the index and pushes the branch to the origin.
func (p aPerson) commits(branch string) string {
	mustGit(p.t, p.dir, "add", "-A")
	mustGit(p.t, p.dir, "commit", "-q", "-m", "resolví los conflictos a mano")
	sha := mustGit(p.t, p.dir, "rev-parse", "HEAD")
	mustGit(p.t, p.dir, "push", "-q", p.i.r.origin, branch)
	return sha
}

// resolves is the usual case: the merge, a.txt resolved with content, pushed.
func (p aPerson) resolves(branch, content string) string {
	p.merges(branch)
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte(content), 0o644))
	return p.commits(branch)
}

func adoptSpec(i readyStory, prep contracts.IntegrationPrepareOutput, commit, branch string) contracts.IntegrationAdoptSpec {
	return contracts.IntegrationAdoptSpec{OperationID: "IO-1", StoryID: "I-1", StoryBranch: "forge/idea", StoryTip: prep.StoryTip, Target: i.target,
		TargetTip: prep.TargetTip, CandidateRef: prep.CandidateRef, Conflicts: prep.Conflicts, Commit: commit, Branch: branch, By: "ana"}
}

func runAdopt(t *testing.T, i readyStory, spec contracts.IntegrationAdoptSpec) contracts.IntegrationAdoptOutput {
	t.Helper()
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone}, hub: NewHub()}
	out, err := w.runIntegrationAdopt(context.Background(), &contracts.RunnerAction{Kind: contracts.KindIntegrationAdopt, ExecutionID: "T-1",
		StepID: "integration_adopt", Workspace: i.ws(), IntegrationAdopt: &spec}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	return out
}

// F3.manual: the merge a person resolved and pushed is fetched, verified
// (parents the target tip and the idea tip, in that order; no marker in the
// conflicted paths nor in what changed) and copied to the candidate branch with
// compare-and-swap, once the worktree where the merge stopped is removed. The
// target and the idea do not move and nothing is pushed.
func TestTheRunnerAdoptsAManualResolution(t *testing.T) {
	i, prep := conflictedStory(t)
	commit := newPerson(t, i, prep).resolves("ana/merge", "both\n")
	origin := mustGit(t, i.r.origin, "rev-parse", "main")
	require.DirExists(t, i.r.candidateDir("IO-1"), "the merge is left in the worktree of the candidate")

	out := runAdopt(t, i, adoptSpec(i, prep, commit, "ana/merge"))
	require.Equal(t, contracts.OutcomeAdopted, out.Outcome, out.Reason+"\n"+out.Diagnostics)
	assert.Equal(t, commit, out.Candidate)
	assert.Equal(t, mustGit(t, i.r.clone, "rev-parse", commit+"^{tree}"), out.CandidateTree)
	assert.Equal(t, prep.TargetTip, out.TargetTip)
	assert.Equal(t, prep.StoryTip, out.StoryTip)
	assert.Equal(t, []string{"a.txt"}, out.Conflicted)
	assert.Equal(t, []string{"a.txt"}, out.ChangedPaths)
	assert.Empty(t, out.OutsidePaths)
	assert.NotEmpty(t, out.AutoMergeTree)

	assert.Equal(t, commit, mustGit(t, i.r.clone, "rev-parse", "forge/integrations/IO-1"), "the candidate branch is on the resolution")
	assert.Equal(t, commit+" "+prep.TargetTip+" "+prep.StoryTip, mustGit(t, i.r.clone, "rev-list", "--parents", "-n", "1", commit))
	assert.Equal(t, "both", mustGit(t, i.r.clone, "show", commit+":a.txt"))
	assert.NoDirExists(t, i.r.candidateDir("IO-1"), "the worktree of the merge in progress is gone")
	assert.Equal(t, prep.TargetTip, mustGit(t, i.r.clone, "rev-parse", "main"), "the target does not move")
	assert.Equal(t, prep.StoryTip, mustGit(t, i.r.clone, "rev-parse", "forge/idea"))
	assert.Equal(t, origin, mustGit(t, i.r.origin, "rev-parse", "main"), "nothing is pushed")

	again := runAdopt(t, i, adoptSpec(i, prep, commit, "ana/merge"))
	assert.Equal(t, contracts.OutcomeAdopted, again.Outcome, "adopting it again finds the branch on it")
}

// F3.manual: what the person did outside the conflicts is reported, so that the
// reviewer and the gate know it.
func TestAManualResolutionReportsWhatItChangedOutsideTheConflicts(t *testing.T) {
	i, prep := conflictedStory(t)
	p := newPerson(t, i, prep)
	p.merges("ana/merge")
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte("both\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "extra.txt"), []byte("extra\n"), 0o644))
	commit := p.commits("ana/merge")

	out := runAdopt(t, i, adoptSpec(i, prep, commit, "ana/merge"))
	require.Equal(t, contracts.OutcomeAdopted, out.Outcome, out.Reason)
	assert.ElementsMatch(t, []string{"a.txt", "extra.txt"}, out.ChangedPaths)
	assert.Equal(t, []string{"extra.txt"}, out.OutsidePaths)
}

// F3.manual: a person who works in the repository of the runner has the
// branch there; the origin does not have it, and the local branch is used.
func TestAManualResolutionOnALocalBranchIsAdopted(t *testing.T) {
	i, prep := conflictedStory(t)
	p := newPerson(t, i, prep)
	p.merges("ana/local")
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte("both\n"), 0o644))
	mustGit(t, p.dir, "add", "-A")
	mustGit(t, p.dir, "commit", "-q", "-m", "resuelto")
	commit := mustGit(t, p.dir, "rev-parse", "HEAD")
	mustGit(t, i.r.clone, "fetch", "-q", p.dir, "ana/local:refs/heads/ana/local")

	out := runAdopt(t, i, adoptSpec(i, prep, commit, "ana/local"))
	require.Equal(t, contracts.OutcomeAdopted, out.Outcome, out.Reason)
	assert.Equal(t, commit, mustGit(t, i.r.clone, "rev-parse", "forge/integrations/IO-1"))
}

// F3.manual: what the runner cannot take is rejected with the reason and
// nothing moves: the candidate branch and its worktree stay as the resolver left
// them, so that the person pushes another commit.
func TestTheRunnerRejectsAManualResolutionThatDoesNotHold(t *testing.T) {
	cases := []struct {
		name, reason string
		// make returns the commit and the branch to adopt.
		make func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (commit, branch string)
	}{
		{"markers", "marcadores de conflicto en a.txt", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			return newPerson(t, i, prep).resolves("ana/merge", conflictText), "ana/merge"
		}},
		{"markers outside the conflicts", "marcadores de conflicto en extra.txt", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			p := newPerson(t, i, prep)
			p.merges("ana/merge")
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte("both\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "extra.txt"), []byte(conflictText), 0o644))
			return p.commits("ana/merge"), "ana/merge"
		}},
		{"parents in the other order", "sus padres son", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			p := newPerson(t, i, prep)
			mustGit(t, p.dir, "checkout", "-q", "-b", "ana/merge", prep.StoryTip)
			_, _ = git(context.Background(), p.dir, "merge", "--no-ff", "--no-commit", prep.TargetTip)
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte("both\n"), 0o644))
			return p.commits("ana/merge"), "ana/merge"
		}},
		{"not a merge", "sus padres son", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			p := newPerson(t, i, prep)
			mustGit(t, p.dir, "checkout", "-q", "-b", "ana/merge", prep.TargetTip)
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte("idea\n"), 0o644))
			return p.commits("ana/merge"), "ana/merge"
		}},
		{"merge of other tips", "sus padres son", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			p := newPerson(t, i, prep)
			mustGit(t, p.dir, "checkout", "-q", "-b", "ana/merge", prep.TargetTip)
			_, _ = git(context.Background(), p.dir, "merge", "--no-ff", "--no-commit", prep.StoryTip+"~1")
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte("both\n"), 0o644))
			return p.commits("ana/merge"), "ana/merge"
		}},
		{"drops what the idea adds", "descarta todo lo que añade la historia", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			p := newPerson(t, i, prep)
			p.merges("ana/merge")
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte("main\n"), 0o644))
			mustGit(t, p.dir, "rm", "-q", "-f", "b.txt")
			return p.commits("ana/merge"), "ana/merge"
		}},
		{"not pushed", "no está en la rama", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			p := newPerson(t, i, prep)
			p.resolves("ana/merge", "both\n")
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "c.txt"), []byte("later\n"), 0o644))
			mustGit(t, p.dir, "add", "-A")
			mustGit(t, p.dir, "commit", "-q", "-m", "sin empujar")
			return mustGit(t, p.dir, "rev-parse", "HEAD"), "ana/merge"
		}},
		{"commit of another branch", "no está en la rama", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			good := newPerson(t, i, prep).resolves("ana/merge", "both\n")
			mustGit(t, i.r.clone, "branch", "other", prep.TargetTip)
			return good, "other"
		}},
		{"unknown branch", "no se encontró en el repositorio", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			return newPerson(t, i, prep).resolves("ana/merge", "both\n"), "ana/nada"
		}},
		{"invalid branch", "no es un nombre de rama", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			return newPerson(t, i, prep).resolves("ana/merge", "both\n"), "--upload-pack=x"
		}},
		{"invalid sha", "no es un sha de commit", func(t *testing.T, i readyStory, prep contracts.IntegrationPrepareOutput) (string, string) {
			return "HEAD~1;rm", "ana/merge"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i, prep := conflictedStory(t)
			commit, branch := tc.make(t, i, prep)
			out := runAdopt(t, i, adoptSpec(i, prep, commit, branch))
			assert.Equal(t, contracts.OutcomeResolutionRejected, out.Outcome)
			assert.Contains(t, out.Reason, tc.reason, out.Diagnostics)
			assert.Empty(t, out.Candidate)
			assert.Equal(t, prep.TargetTip, mustGit(t, i.r.clone, "rev-parse", "forge/integrations/IO-1"), "the candidate branch is where it was")
			assert.DirExists(t, i.r.candidateDir("IO-1"), "and so is the merge in progress")
			assert.Equal(t, prep.TargetTip, mustGit(t, i.r.clone, "rev-parse", "main"))
			assert.Equal(t, prep.StoryTip, mustGit(t, i.r.clone, "rev-parse", "forge/idea"))
		})
	}
}

// F3.manual: a candidate branch that is not at a state of the operation (the
// target tip, or a merge of the same tips) is not taken over: another process
// put something there.
func TestAManualResolutionDoesNotOverwriteAForeignCandidateBranch(t *testing.T) {
	i, prep := conflictedStory(t)
	commit := newPerson(t, i, prep).resolves("ana/merge", "both\n")
	require.NoError(t, os.RemoveAll(i.r.candidateDir("IO-1")))
	mustGit(t, i.r.clone, "worktree", "prune")
	mustGit(t, i.r.clone, "update-ref", "refs/heads/forge/integrations/IO-1", prep.StoryTip)

	out := runAdopt(t, i, adoptSpec(i, prep, commit, "ana/merge"))
	assert.Equal(t, contracts.OutcomeResolutionRejected, out.Outcome)
	assert.Contains(t, out.Reason, "no se pudo llevar a la resolución de la persona")
	assert.Equal(t, prep.StoryTip, mustGit(t, i.r.clone, "rev-parse", "forge/integrations/IO-1"))
}

func TestAnAdoptActionWithoutWhatItNeedsFails(t *testing.T) {
	i, prep := conflictedStory(t)
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone}, hub: NewHub()}
	good := adoptSpec(i, prep, "abc1234", "ana/merge")
	for name, mutate := range map[string]func(*contracts.IntegrationAdoptSpec){
		"no tips":   func(s *contracts.IntegrationAdoptSpec) { s.TargetTip = "" },
		"other ref": func(s *contracts.IntegrationAdoptSpec) { s.CandidateRef = "refs/heads/main" },
		"target":    func(s *contracts.IntegrationAdoptSpec) { s.Target = "HEAD" },
		"unknown":   func(s *contracts.IntegrationAdoptSpec) { s.StoryTip = "0000000000000000000000000000000000000001" },
	} {
		t.Run(name, func(t *testing.T) {
			spec := good
			mutate(&spec)
			_, err := w.runIntegrationAdopt(context.Background(), &contracts.RunnerAction{ExecutionID: "T-1", Workspace: i.ws(), IntegrationAdopt: &spec}, slog.New(slog.DiscardHandler))
			assert.Error(t, err)
		})
	}
	_, err := w.runIntegrationAdopt(context.Background(), &contracts.RunnerAction{ExecutionID: "T-1", Workspace: i.ws()}, slog.New(slog.DiscardHandler))
	assert.Error(t, err)
	_, err = w.runIntegrationAdopt(context.Background(), &contracts.RunnerAction{ExecutionID: "T-1", IntegrationAdopt: &good}, slog.New(slog.DiscardHandler))
	assert.Error(t, err)
}
