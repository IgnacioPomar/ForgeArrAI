package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dor/internal/gitname"
	"dor/pkg/contracts"
)

// defaultResolveTimeout limits an attempt of the conflict resolver whose
// spec sets no limit.
const defaultResolveTimeout = 30 * time.Minute

// mergeContextPlaceholder is where the prompt rendered by the server wants
// the merge context only the runner can read.
const mergeContextPlaceholder = "{{merge_context}}"

// runResolveConflicts runs one attempt of the conflict resolver (see
// ResolveConflictsSpec) in the worktree of the candidate of an integration,
// in the middle of the merge --no-ff of the story: the agent edits the files
// and the index, with the model and prompt of the spec and within its time
// limit. The runner then verifies what it left, deterministically: no ref
// moved (the target, the story, the remotes; the candidate branch did not
// get a commit), the merge is still the one of the tips of the spec, no
// path is unmerged, nothing is unstaged or untracked, no conflict marker is
// left in a conflicted path, every conflicted path is explained and every
// other path the resolution changed from the automatic merge is justified.
// Only then it makes the merge commit itself (two parents: the target tip,
// then the story tip), on the candidate branch, and removes the worktree. An
// attempt that does not pass is rejected with the reason and its worktree
// left for the next one; a question for a person leaves it as it is. Nothing
// is pushed and neither the target nor the story moves. Only an action that
// cannot be run as asked (an invalid spec, a repository it cannot read, a
// worktree that is not the candidate's) is a failure.
func (w *Worker) runResolveConflicts(ctx context.Context, action *contracts.RunnerAction, sink *eventSink) (contracts.ResolveConflictsOutput, error) {
	spec, ws := action.ResolveConflicts, action.Workspace
	out := contracts.ResolveConflictsOutput{TargetTip: spec.TargetTip, StoryTip: spec.StoryTip, Model: spec.Model, PromptRef: spec.PromptRef, SessionID: spec.SessionID}
	if err := checkResolveSpec(spec, ws); err != nil {
		return out, err
	}
	repo, err := integrationRepo(ctx, w.cfg.RepoRoot, ws)
	if err != nil {
		return out, workspaceError(err)
	}
	dir := integrationDir(w.cfg.Workdir, action.ExecutionID, spec.OperationID)
	r := resolution{spec: spec, repo: repo, executionID: action.ExecutionID, m: candidateMerge{repo: repo, executionID: action.ExecutionID,
		dir: filepath.Join(dir, "candidate"), checkDir: filepath.Join(dir, "check"), spec: &contracts.IntegrationPrepareSpec{
			OperationID: spec.OperationID, StoryID: spec.StoryID, StoryBranch: spec.StoryBranch, StoryTip: spec.StoryTip, Target: spec.Target,
			CandidateRef: spec.CandidateRef, Title: spec.Title}}}
	conflicts, why, err := r.ensure(ctx)
	if err != nil {
		return out, workspaceError(err)
	}
	if why != "" {
		return r.reject(out, why, ""), nil
	}
	out.Conflicted = r.conflicted(conflicts)
	if out.AutoMergeTree, err = autoMergeTree(ctx, repo, spec.TargetTip, spec.StoryTip); err != nil {
		return out, workspaceError(err)
	}
	guard, err := guardRefs(ctx, repo, r.m.dir, r.m.branch(), action.ExecutionID, spec.Target, spec.StoryBranch)
	if err != nil {
		return out, workspaceError(err)
	}

	handoffPath := filepath.Join(executionDir(w.cfg.Workdir, action.ExecutionID), fmt.Sprintf("handoff-resolve-%s-%d-a%d.json", spec.OperationID, spec.Attempt, action.Attempt))
	_ = os.Remove(handoffPath)
	prompt := resolverPrompt(spec, r.mergeContext(ctx, conflicts), handoffPath)
	logPath := filepath.Join(w.cfg.Workdir, "logs", fmt.Sprintf("%s-a%d.resolve.jsonl", action.ID, action.Attempt))
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return out, err
	}
	logFile, err := os.Create(logPath)
	if err != nil {
		return out, err
	}
	defer logFile.Close()
	out.LogsRef = logPath

	timeout := time.Duration(spec.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultResolveTimeout
	}
	model := spec.Model
	if model == "" {
		model = "por defecto"
	}
	w.hub.Line(PanelAgent, "")
	resolveHeader := fmt.Sprintf("━━ resolución de conflictos · intento %d/%d · %s · %s · sesión %s — %s en %s",
		spec.Attempt, spec.MaxAttempts, model, orDefault(spec.PromptRef, "prompt integrado"), short(spec.SessionID), spec.StoryBranch, spec.Target)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	stream, res, runErr := w.invokeAgent(runCtx, agentCall{
		dir: r.m.dir, model: spec.Model, sessionID: spec.SessionID,
		// A retried work item continues the session it already created.
		resume: action.Attempt > 1, delta: prompt, full: prompt,
		handoffPath: handoffPath, log: logFile, sink: sink,
		header: func(label, sessionID string) string {
			if label == "main" {
				return resolveHeader
			}
			return fmt.Sprintf("━━ resolución de conflictos · nueva sesión %s", short(sessionID))
		},
		event: map[string]any{"invocation": action.StepID + "-" + fmt.Sprint(spec.Attempt), "role": spec.Role, "prompt_ref": spec.PromptRef, "conflicts": len(conflicts)},
	})
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)
	cancel()
	out.Invocation = &res.Invocation
	if stream.sessionID != "" {
		out.SessionID = stream.sessionID
	} else if res.SessionID != "" {
		out.SessionID = res.SessionID
	}
	if stream.done {
		out.CostUSD, out.DurationMS, out.NumTurns = &stream.costUSD, &stream.durationMS, &stream.numTurns
		out.Usage = stream.usage
	}
	// Whatever the agent did, it must not have touched other refs.
	if gerr := guard.check(); gerr != nil {
		w.hub.Line(PanelAgent, "✖ "+gerr.Error())
		return r.reject(out, "the resolver touched refs it must not touch", gerr.Error()), nil
	}
	switch {
	case ctx.Err() != nil:
		return out, ctx.Err()
	case timedOut:
		return r.reject(out, fmt.Sprintf("the resolver did not finish within its time limit (%s)", timeout), ""), nil
	case runErr != nil:
		return r.reject(out, "the resolver failed", runErr.Error()), nil
	}

	raw, err := os.ReadFile(handoffPath)
	if err != nil {
		return r.reject(out, "the resolver wrote no handoff to "+handoffPath, ""), nil
	}
	h, err := parseResolverHandoff(raw)
	if err != nil {
		return r.reject(out, "the handoff of the resolver is not valid", err.Error()), nil
	}
	out.Summary, out.Resolutions, out.OutsideChanges = strings.TrimSpace(h.Summary), h.Resolutions, h.OutsideChanges
	if h.Outcome == contracts.OutcomeNeedsHuman {
		if len(h.Questions) == 0 {
			return r.reject(out, "the resolver stopped for a person without a question", ""), nil
		}
		out.Outcome, out.NeedsHuman = contracts.OutcomeNeedsHuman, &contracts.NeedsHuman{Questions: h.Questions}
		w.hub.Line(PanelAgent, "⏸ el resolutor necesita a una persona: "+strings.Join(h.Questions, " · "))
		return out, nil
	}
	out = r.commit(ctx, out)
	w.hub.Line(PanelTools, resolutionLine(spec, out))
	return out, nil
}

// checkResolveSpec rejects a resolve_conflicts action that lacks what it
// needs.
func checkResolveSpec(spec *contracts.ResolveConflictsSpec, ws *contracts.Workspace) error {
	unsupported := func(format string, args ...any) error {
		return &deliveryError{"unsupported_action", fmt.Sprintf(format, args...)}
	}
	switch {
	case spec == nil:
		return unsupported("resolve_conflicts without its spec")
	case ws == nil:
		return unsupported("resolve_conflicts without a workspace")
	case spec.OperationID == "" || spec.StoryTip == "" || spec.TargetTip == "" || spec.SessionID == "":
		return unsupported("resolve_conflicts without operation, tips or session")
	case gitname.IntegrationRef(spec.OperationID) == "" || spec.CandidateRef != gitname.IntegrationRef(spec.OperationID):
		return unsupported("the candidate ref %q is not the one of the operation %q", spec.CandidateRef, spec.OperationID)
	case !gitname.Valid(spec.StoryBranch) || !gitname.Valid(spec.Target) || spec.Target == "HEAD":
		return unsupported("resolve_conflicts with an invalid story branch %q or target %q", spec.StoryBranch, spec.Target)
	case strings.TrimSpace(spec.Title) == "" || strings.ContainsAny(spec.Title, "\r\n"):
		return unsupported("the title of the integration must be one line that is not empty: %q", spec.Title)
	}
	return nil
}

// resolution is one resolve_conflicts action on repo, in the worktree of the
// candidate (m.dir).
type resolution struct {
	spec              *contracts.ResolveConflictsSpec
	repo, executionID string
	m                 candidateMerge
}

// ensure leaves the worktree of the candidate in the middle of the merge of
// the tips of the spec and returns its conflicts. A merge of those tips in
// progress is taken as it is (an earlier attempt may have left part of its
// resolution); otherwise the merge is made again, from the resolution the
// gate rejected (PreviousCandidate, staged) when there is one, so that the
// agent corrects it. why says why it cannot be resolved here.
func (r resolution) ensure(ctx context.Context) (conflicts []contracts.IntegrationConflict, why string, err error) {
	dir, branch := r.m.dir, r.m.branch()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if same, err := sameRepo(ctx, dir, r.repo); err != nil || !same {
			return nil, "", fmt.Errorf("the candidate worktree %s does not belong to %s: remove it by hand", dir, r.repo)
		}
		head, _ := git(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD")
		merging, _ := git(ctx, dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD")
		tip, _ := headCommit(ctx, dir)
		if head == branch && merging == r.spec.StoryTip && tip == r.spec.TargetTip {
			conflicts, err := unmergedPaths(ctx, dir)
			return conflicts, "", err
		}
	}
	if owner, _ := git(ctx, r.repo, "config", "--get", "branch."+branch+"."+forgeOperationKey); owner != "" && owner != r.spec.OperationID {
		return nil, fmt.Sprintf("the candidate branch %s belongs to the operation %s, not to %s", branch, owner, r.spec.OperationID), nil
	}
	prev := r.spec.PreviousCandidate
	if prev != "" {
		parents, err := git(ctx, r.repo, "rev-list", "--parents", "-n", "1", prev)
		if err != nil || parents != strings.Join([]string{prev, r.spec.TargetTip, r.spec.StoryTip}, " ") {
			return nil, fmt.Sprintf("the previous resolution %s is not a merge of %s and %s", short(prev), short(r.spec.TargetTip), short(r.spec.StoryTip)), nil
		}
		// The candidate branch goes back to the target tip: the rejected
		// resolution is kept until the story is archived.
		if keep := gitname.AbandonedRef(r.executionID, prev); keep != "" {
			if _, err := git(ctx, r.repo, "update-ref", keep, prev); err != nil {
				return nil, "", err
			}
		}
	}
	if conflicts, err = r.m.candidateAt(ctx, r.spec.TargetTip, r.spec.StoryTip); err != nil {
		return nil, "", err
	}
	if len(conflicts) == 0 {
		said, _ := gitCombined(ctx, dir, "-c", "rerere.enabled=false", "-c", "merge.conflictStyle=diff3", "-c", "core.hooksPath=/dev/null",
			"merge", "--no-ff", "--no-commit", "--no-edit", r.spec.StoryTip)
		if merging, _ := git(ctx, dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); merging != r.spec.StoryTip {
			return nil, fmt.Sprintf("git did not leave the merge of %s in %s in progress: %s", short(r.spec.StoryTip), branch, tail(said, 2000)), nil
		}
		if conflicts, err = unmergedPaths(ctx, dir); err != nil {
			return nil, "", err
		}
		if len(conflicts) == 0 && prev == "" {
			return nil, "the merge of the story no longer stops on conflicts: prepare the integration again", nil
		}
	}
	if prev != "" {
		// The resolution the gate rejected, staged on the merge in progress.
		if _, err := git(ctx, dir, "read-tree", "--reset", "-u", prev); err != nil {
			return nil, "", err
		}
		return nil, "", nil
	}
	return conflicts, "", nil
}

// conflicted are the paths in conflict: those the merge stopped on (the
// spec) and those still unmerged in the worktree, sorted.
func (r resolution) conflicted(now []contracts.IntegrationConflict) []string {
	var out []string
	for _, k := range slices.Concat(r.spec.Conflicts, now) {
		if !slices.Contains(out, k.Path) {
			out = append(out, k.Path)
		}
	}
	slices.Sort(out)
	return out
}

// reject reports an attempt whose resolution cannot be committed: the
// worktree stays as the attempt left it, for the next one.
func (r resolution) reject(out contracts.ResolveConflictsOutput, reason, diagnostics string) contracts.ResolveConflictsOutput {
	out.Outcome, out.Reason, out.Diagnostics = contracts.OutcomeResolutionRejected, reason, tail(strings.TrimSpace(diagnostics), 8192)
	out.Candidate, out.CandidateTree = "", ""
	return out
}

// commit verifies the resolution the agent left and, when it holds, makes
// the merge commit on it and removes the worktree.
func (r resolution) commit(ctx context.Context, out contracts.ResolveConflictsOutput) contracts.ResolveConflictsOutput {
	dir, spec := r.m.dir, r.spec
	if head, _ := headCommit(ctx, dir); head != spec.TargetTip {
		return r.reject(out, fmt.Sprintf("the worktree is at %s, not at the target tip %s: the resolver must not commit", short(head), short(spec.TargetTip)), "")
	}
	if merging, _ := git(ctx, dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); merging != spec.StoryTip {
		return r.reject(out, "the merge of the story is no longer in progress: the resolver must not abort or conclude it", "")
	}
	if left, err := unmergedPaths(ctx, dir); err != nil || len(left) > 0 {
		var paths []string
		for _, k := range left {
			paths = append(paths, k.Path)
		}
		return r.reject(out, fmt.Sprintf("%d path(s) are still unmerged: %s", len(left), strings.Join(paths, ", ")), errText(err))
	}
	unstaged, err1 := git(ctx, dir, "diff", "--name-only")
	untracked, err2 := git(ctx, dir, "ls-files", "--others", "--exclude-standard")
	if err := errors.Join(err1, err2); err != nil || unstaged != "" || untracked != "" {
		return r.reject(out, "the resolution is not all staged: stage it with git add (git rm), and leave no untracked file",
			strings.TrimSpace("unstaged:\n"+unstaged+"\nuntracked:\n"+untracked+"\n"+errText(err)))
	}
	if marked := r.markers(ctx, out.Conflicted); len(marked) > 0 {
		return r.reject(out, "conflict markers are left in "+strings.Join(marked, ", "), "")
	}
	tree, err := git(ctx, dir, "write-tree")
	if err != nil {
		return r.reject(out, "the tree of the resolution could not be written", err.Error())
	}
	changed, err := git(ctx, r.repo, "diff", "--name-only", "--no-renames", out.AutoMergeTree, tree)
	if err != nil {
		return r.reject(out, "the resolution could not be compared with the automatic merge", err.Error())
	}
	out.ChangedPaths, out.OutsidePaths = nil, nil
	for _, p := range strings.Split(changed, "\n") {
		if p == "" {
			continue
		}
		out.ChangedPaths = append(out.ChangedPaths, p)
		if !slices.Contains(out.Conflicted, p) {
			out.OutsidePaths = append(out.OutsidePaths, p)
		}
	}
	if missing := unexplained(out.Conflicted, out.Resolutions); len(missing) > 0 {
		return r.reject(out, "the handoff does not explain the resolution of "+strings.Join(missing, ", ")+` ("resolutions": path, decision, justification)`, "")
	}
	// A change outside the conflicts is not a reason to refuse a resolution that
	// builds: the gate runs its tests and an adversary reviews it, with these
	// paths. One the agent did not justify is only reported.
	unjustified := unexplained(out.OutsidePaths, out.OutsideChanges)
	if targetTree, err := treeOf(ctx, r.repo, spec.TargetTip); err == nil && targetTree == tree {
		return r.reject(out, fmt.Sprintf("the resolution leaves the tree of %s as it was: it drops everything the story adds", spec.Target), "")
	}
	prep := contracts.IntegrationPrepareOutput{CandidateRef: spec.CandidateRef, StoryTip: spec.StoryTip, TargetTip: spec.TargetTip}
	if _, err := gitInput(ctx, dir, nil, r.message(prep), "-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null",
		"commit", "--quiet", "--no-verify", "--cleanup=verbatim", "-F", "-"); err != nil {
		return r.reject(out, "the merge commit of the resolution could not be made", err.Error())
	}
	candidate, err := headCommit(ctx, dir)
	if err != nil {
		return r.reject(out, "the merge commit of the resolution cannot be read", err.Error())
	}
	if got, err := treeOf(ctx, dir, candidate); err != nil || got != tree {
		return r.reject(out, fmt.Sprintf("the merge commit %s does not have the resolved tree %s", short(candidate), short(tree)), errText(err))
	}
	prepared, err := r.m.prepared(ctx, prep, candidate)
	if err != nil {
		return r.reject(out, "the merge commit of the resolution is not the candidate", err.Error())
	}
	out.Outcome, out.Candidate, out.CandidateTree = contracts.OutcomeResolved, candidate, prepared.CandidateTree
	out.Cleaned, out.Warnings = prepared.Cleaned, prepared.Warnings
	if len(unjustified) > 0 {
		out.Warnings = append(out.Warnings, "el resolutor cambió, sin justificarlo, rutas fuera de los conflictos: "+strings.Join(unjustified, ", "))
	}
	return out
}

// message is the message of the merge commit of a resolution: the one of
// the candidate, with the resolver, its model and its prompt.
func (r resolution) message(prep contracts.IntegrationPrepareOutput) string {
	var b strings.Builder
	b.WriteString(r.m.message(prep))
	for _, t := range [][2]string{{"Forge-Conflicts-Resolved-By", r.spec.Role}, {"Forge-Resolver-Model", r.spec.Model}, {"Forge-Resolver-Prompt", r.spec.PromptRef}} {
		if t[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", t[0], t[1])
		}
	}
	return b.String()
}

// markers are the paths, among the conflicted ones, whose staged text still
// holds a conflict marker.
func (r resolution) markers(ctx context.Context, paths []string) []string {
	var out []string
	for _, p := range paths {
		content, err := git(ctx, r.m.dir, "show", ":0:"+p)
		if err != nil || strings.IndexByte(content[:min(len(content), 8000)], 0) >= 0 {
			continue // gone, or binary
		}
		if hasConflictMarker(content) {
			out = append(out, p)
		}
	}
	return out
}

// hasConflictMarker reports whether a line of the text starts a conflict
// marker of git.
func hasConflictMarker(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "<<<<<<< ") || strings.HasPrefix(line, ">>>>>>> ") || strings.HasPrefix(line, "||||||| ") {
			return true
		}
	}
	return false
}

// unexplained are the paths with no entry, or an entry without
// justification, among what the agent said.
func unexplained(paths []string, said []contracts.ConflictResolution) []string {
	var out []string
	for _, p := range paths {
		if !slices.ContainsFunc(said, func(x contracts.ConflictResolution) bool {
			return x.Path == p && strings.TrimSpace(x.Justification) != ""
		}) {
			out = append(out, p)
		}
	}
	return out
}

// autoMergeTree is the tree git merges on its own from the two tips, with
// the conflicts written in it: what the resolution is compared with.
func autoMergeTree(ctx context.Context, repo, ours, theirs string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-c", "merge.conflictStyle=diff3", "merge-tree", "--write-tree", "--no-messages", "--name-only", ours, theirs)
	cmd.Dir = repo
	raw, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		return "", fmt.Errorf("git merge-tree %s %s: %w", short(ours), short(theirs), err)
	}
	tree, _, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	if tree == "" {
		return "", fmt.Errorf("git merge-tree %s %s wrote no tree", short(ours), short(theirs))
	}
	return tree, nil
}

// mergeContext is what the resolver needs to read the merge: git status and
// the base, ours and theirs versions of each conflict (cut when long: git
// show gives them whole).
func (r resolution) mergeContext(ctx context.Context, conflicts []contracts.IntegrationConflict) string {
	const maxVersion = 6000
	var b strings.Builder
	status, _ := git(ctx, r.m.dir, "status", "--short", "--untracked-files=all")
	fmt.Fprintf(&b, "### git status --short\n\n```\n%s\n```\n", tail(status, 8000))
	if len(conflicts) == 0 {
		b.WriteString("\nNo path is unmerged: the worktree holds, staged, the resolution of an earlier attempt to correct.\n")
	}
	sides := []struct{ stage, label string }{{"1", "base (merge base)"}, {"2", "ours (" + r.spec.Target + ")"}, {"3", "theirs (" + r.spec.StoryBranch + ")"}}
	for _, k := range conflicts {
		fmt.Fprintf(&b, "\n### %s (%s, %s)\n\n", k.Path, k.Kind, k.Code)
		for _, s := range sides {
			content, err := git(ctx, r.m.dir, "show", ":"+s.stage+":"+k.Path)
			switch {
			case err != nil:
				fmt.Fprintf(&b, "- %s: absent\n", s.label)
			case strings.IndexByte(content[:min(len(content), 8000)], 0) >= 0:
				fmt.Fprintf(&b, "- %s: binary, %d bytes\n", s.label, len(content))
			default:
				cut := ""
				if len(content) > maxVersion {
					content, cut = content[:maxVersion], fmt.Sprintf("\n[cut: git show :%s:%s has all of it]", s.stage, k.Path)
				}
				fmt.Fprintf(&b, "- %s, git show :%s:%s:\n\n```\n%s\n```%s\n", s.label, s.stage, k.Path, content, cut)
			}
		}
	}
	return b.String()
}

// resolverHandoff is the handoff of the conflict resolver.
type resolverHandoff struct {
	Summary        string                         `json:"summary"`
	Outcome        string                         `json:"outcome,omitempty"`
	Questions      []string                       `json:"questions,omitempty"`
	Resolutions    []contracts.ConflictResolution `json:"resolutions,omitempty"`
	OutsideChanges []contracts.ConflictResolution `json:"outside_changes,omitempty"`
}

// parseResolverHandoff reads the handoff of the resolver, its questions and
// paths trimmed.
func parseResolverHandoff(raw []byte) (resolverHandoff, error) {
	var h resolverHandoff
	if err := json.Unmarshal(raw, &h); err != nil {
		return h, fmt.Errorf("the handoff is not a JSON object with summary, resolutions and outside_changes: %v", err)
	}
	var questions []string
	for _, q := range h.Questions {
		if q = strings.TrimSpace(q); q != "" {
			questions = append(questions, q)
		}
	}
	h.Questions = questions
	for _, list := range [][]contracts.ConflictResolution{h.Resolutions, h.OutsideChanges} {
		for i := range list {
			list[i].Path = strings.TrimSpace(list[i].Path)
		}
	}
	if h.Outcome != contracts.OutcomeNeedsHuman && strings.TrimSpace(h.Summary) == "" {
		return h, errors.New(`the handoff needs a "summary"`)
	}
	return h, nil
}

// resolverPrompt is the prompt of an attempt: the one the server rendered
// from the versioned template, with the merge context and the handoff path
// only the runner knows, or the built-in one. The rules of the delivery are
// added when the template forgot where the handoff goes.
func resolverPrompt(spec *contracts.ResolveConflictsSpec, mergeContext, handoffPath string) string {
	if spec.Prompt == "" {
		return builtinResolverPrompt(spec, mergeContext, handoffPath)
	}
	prompt := strings.ReplaceAll(serverPrompt(spec.Prompt, handoffPath), mergeContextPlaceholder, mergeContext)
	if !strings.Contains(spec.Prompt, mergeContextPlaceholder) {
		prompt += "\n\n## Merge context\n\n" + mergeContext
	}
	if !strings.Contains(prompt, handoffPath) {
		prompt += "\n\n" + resolverRules(handoffPath)
	}
	return prompt
}

// builtinResolverPrompt is the prompt of a task created without a pinned
// prompt for its resolver.
func builtinResolverPrompt(spec *contracts.ResolveConflictsSpec, mergeContext, handoffPath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the conflict resolver of the ForgeArrAI platform. You work in a git worktree of the candidate branch of an integration, "+
		"in the middle of a merge (%s) of the story branch %s into %s that stopped on conflicts.\n\n", spec.Strategy, spec.StoryBranch, spec.Target)
	fmt.Fprintf(&b, "- Target %s at %s: \"ours\", the first parent.\n- Idea %s at %s: \"theirs\", the second parent.\n- Merge base: %s.\n\n",
		spec.Target, spec.TargetTip, spec.StoryBranch, spec.StoryTip, spec.MergeBase)
	fmt.Fprintf(&b, "This is attempt %d of %d.\n\n## Conflicts\n\n", spec.Attempt, spec.MaxAttempts)
	for _, k := range spec.Conflicts {
		fmt.Fprintf(&b, "- %s (%s, %s)\n", k.Path, k.Kind, k.Code)
	}
	fmt.Fprintf(&b, "\n## Merge context\n\n%s\n## Plan of the story (what the story must achieve)\n\n%s\n\n", mergeContext, spec.Spec)
	if len(spec.HumanDecisions) > 0 {
		b.WriteString("## Decisions of people\n\nFollow them; they prevail over the rest:\n\n- " + strings.Join(spec.HumanDecisions, "\n- ") + "\n\n")
	}
	if spec.Diagnostics != "" {
		b.WriteString("## Why the previous attempt was not accepted\n\n```\n" + spec.Diagnostics + "\n```\n\n")
	}
	b.WriteString(`## How to resolve

- Keep the intent of both sides: what the target gained since the merge base and what the story implements. Drop a change of either side only when the other makes it obsolete, and say so.
- Resolve every conflicted path: edit the file, remove every conflict marker and stage it with git add (git rm for a path that must go). For a binary file take a whole version only as a person decided.
- Change a path outside the conflicted ones only when the merge needs it to build or to pass its tests, and justify each one.
- Do NOT commit, do not run git merge --continue or --abort, do not reset, do not switch, create, move or delete branches, do not fetch or push and do not change the remotes: the platform verifies your resolution and makes the merge commit.
- If the right resolution is ambiguous, do not guess: ask.

`)
	b.WriteString(resolverRules(handoffPath))
	return b.String()
}

// resolverRules is the output contract of the resolver.
func resolverRules(handoffPath string) string {
	return fmt.Sprintf(`## Delivery rules

1. Leave the whole resolution staged: no unmerged path, nothing unstaged and no untracked file.
2. Write the handoff as a JSON object to this absolute path (outside the repository): %s
   Fields: "summary" (what you did and why), "resolutions": one entry per conflicted path, {"path", "decision": "ours" | "theirs" | "both" | "rewrite" | "delete", "justification"},
   and "outside_changes": an array (empty when there is none) of {"path", "justification"}, one per path you changed outside the conflicted ones.
3. After writing the handoff, end your turn.

## When you cannot go on

If you cannot resolve the conflicts without a decision from a person, stop and write the handoff to %s with "outcome": "needs_human", a "summary" and "questions": an array of strings, one concrete question each. Leave the worktree as it is.
`, handoffPath, handoffPath)
}

// resolutionLine is the panel line of an attempt of the resolver.
func resolutionLine(spec *contracts.ResolveConflictsSpec, out contracts.ResolveConflictsOutput) string {
	if out.Outcome == contracts.OutcomeResolved {
		return fmt.Sprintf("✔ conflictos resueltos: candidata %s, merge de %s en %s (%s), pendiente de comprobar; %s no se mueve (sin push)",
			short(out.Candidate), spec.StoryBranch, spec.Target, short(spec.TargetTip), spec.Target)
	}
	return "✖ resolución rechazada: " + out.Reason
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
