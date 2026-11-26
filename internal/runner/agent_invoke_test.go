package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dor/pkg/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAgentCLI is a Claude that logs argv and stdin of each call. A resume
// fails the way AGENT_FAKE_MODE says (default: the session does not exist);
// any other call commits and delivers.
//
//	lost       "No conversation found": the session is gone
//	generic    a result with an error and a cost of 0.1, then exit 1
//	limit      the usage limit of the provider
//	overbudget the CLI stops at its cost cap
//	sleep      takes longer than any time limit
func fakeAgentCLI(t *testing.T) (cli, calls string) {
	t.Helper()
	dir := t.TempDir()
	cli, calls = filepath.Join(dir, "fake-agent"), filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(cli, []byte(`#!/bin/sh
if [ "$1" = --help ]; then
  echo "  --effort <level>"; echo "  --max-budget-usd <amount>"; echo "  --disallowedTools, --disallowed-tools <tools...>"; exit 0
fi
printf 'ARGS %s\n' "$*" >> "`+calls+`"
prompt="$(cat)"
printf 'PROMPT %s\n=====\n' "$prompt" >> "`+calls+`"
case "$*" in
  *--resume*)
    case "${AGENT_FAKE_MODE:-lost}" in
      lost) echo 'No conversation found with session ID: old' >&2; exit 1 ;;
      limit) echo "You've hit your session limit · resets 11:40am (UTC)" >&2; exit 1 ;;
      generic)
        printf '{"type":"result","subtype":"error_during_execution","is_error":true,"total_cost_usd":0.1,"num_turns":1,"session_id":"old"}\n'
        echo boom >&2; exit 1 ;;
      overbudget)
        printf '{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":0.5,"num_turns":1,"session_id":"old"}\n'
        exit 1 ;;
      sleep) sleep 30 ;;
    esac
    ;;
esac
# Never touch a repository the test did not create: only a delivery (with a
# handoff path) commits.
[ -n "$FORGE_HANDOFF_PATH" ] || exit 2
echo fixed > fixed.txt
git add fixed.txt
git commit -qm fix
printf '{"summary":"fixed","commit":"%s"}' "$(git rev-parse HEAD)" > "$FORGE_HANDOFF_PATH"
printf '{"type":"result","subtype":"success","session_id":"fresh","total_cost_usd":0.25,"num_turns":1}\n'
`), 0o755))
	return cli, calls
}

// correction runs a correction of the step whose session "old" is resumed
// first, with the CLI failing as mode says.
func correction(t *testing.T, mode string, mutate func(*contracts.AgentSpec)) (contracts.AgentOutput, error, string) {
	t.Helper()
	t.Setenv("AGENT_FAKE_MODE", mode)
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := r.ws("T-fix")
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, r.clone, "T-fix", ws)
	require.NoError(t, err)
	head := mustGit(t, tw.dir, "rev-parse", "HEAD")
	cli, calls := fakeAgentCLI(t)
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: cli}, hub: NewHub()}
	spec := &contracts.AgentSpec{Spec: "build the thing", SessionID: "old", Resume: true, TestedCommit: head, Diagnostics: "boom in Sum", TestCommand: []string{"go", "test"}}
	if mutate != nil {
		mutate(spec)
	}
	out, err := w.runAgent(ctx, &contracts.RunnerAction{ID: "fix", ExecutionID: "T-fix", Attempt: 1, Round: 1, MaxCorrections: 3, Workspace: ws, InputGitCommit: head, Agent: spec}, &eventSink{})
	raw, _ := os.ReadFile(calls)
	return out, err, string(raw)
}

// A correction whose session is gone starts a new session with the whole
// specification and the feedback, not only the delta, and says so in the
// invocation of its output.
func TestAgentCorrectionFallsBackToANewSessionWithTheWholeContext(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := r.ws("T-fix")
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, r.clone, "T-fix", ws)
	require.NoError(t, err)
	head := mustGit(t, tw.dir, "rev-parse", "HEAD")
	cli, calls := fakeAgentCLI(t)
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: cli}, hub: NewHub()}
	out, err := w.runAgent(ctx, &contracts.RunnerAction{ID: "fix", ExecutionID: "T-fix", Attempt: 1, Round: 1, MaxCorrections: 3, Workspace: ws, InputGitCommit: head,
		Agent: &contracts.AgentSpec{Spec: "build the thing", SessionID: "old", Resume: true, TestedCommit: head, Diagnostics: "boom in Sum", TestCommand: []string{"go", "test"}}}, &eventSink{})
	require.NoError(t, err)
	assert.Equal(t, contracts.OutcomeDelivered, out.Outcome)

	raw, err := os.ReadFile(calls)
	require.NoError(t, err)
	log := string(raw)
	assert.Contains(t, log, "--resume old", "the correction first resumes the session of the step")
	assert.Contains(t, log, "--session-id", "and falls back to a new one")
	assert.Contains(t, log, "boom in Sum")
	assert.Contains(t, log, "build the thing", "the new session gets the specification too")
	assert.Contains(t, log, "inspect git log and git status")

	inv := out.Invocation
	require.NotNil(t, inv)
	assert.Equal(t, "claude", inv.Family)
	assert.True(t, inv.RequestedResume)
	assert.True(t, inv.Fallback)
	assert.True(t, inv.SessionLost)
	assert.False(t, inv.Resumed)
	assert.Equal(t, contracts.PromptSentFull, inv.PromptSent)
	require.Len(t, inv.Invocations, 2)
	assert.Equal(t, "main", inv.Invocations[0].Label)
	assert.Equal(t, contracts.PromptSentDelta, inv.Invocations[0].PromptSent)
	assert.Equal(t, "fallback-stateless", inv.Invocations[1].Label)
	assert.Equal(t, "fresh", out.SessionID)
}

// The first attempt of a step sends the whole prompt to a new session.
func TestAgentFirstAttemptSendsTheFullPrompt(t *testing.T) {
	r := newRunnerRepo(t)
	ctx := context.Background()
	ws := r.ws("T-new")
	tw, err := prepareExecutionWorkspace(ctx, r.workdir, r.clone, "T-new", ws)
	require.NoError(t, err)
	head := mustGit(t, tw.dir, "rev-parse", "HEAD")
	cli, calls := fakeAgentCLI(t)
	w := &Worker{cfg: Config{Workdir: r.workdir, RepoRoot: r.clone, ClaudeBin: cli}, hub: NewHub()}
	out, err := w.runAgent(ctx, &contracts.RunnerAction{ID: "new", ExecutionID: "T-new", Attempt: 1, Workspace: ws, InputGitCommit: head,
		Agent: &contracts.AgentSpec{Spec: "build the thing", SessionID: "brand-new", TestCommand: []string{"go", "test"}}}, &eventSink{})
	require.NoError(t, err)
	raw, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "--resume")
	require.NotNil(t, out.Invocation)
	assert.False(t, out.Invocation.RequestedResume)
	assert.False(t, out.Invocation.Fallback)
	assert.Equal(t, contracts.PromptSentFull, out.Invocation.PromptSent)
	assert.Len(t, out.Invocation.Invocations, 1)
}

// The prompt pinned by the server for a correction holds only the feedback:
// the new session that replaces a lost one also gets the specification.
func TestAgentPinnedCorrectionFallbackKeepsTheSpecification(t *testing.T) {
	out, err, calls := correction(t, "lost", func(s *contracts.AgentSpec) { s.Prompt = "PINNED FIX: the tests failed on {{handoff_path}}" })
	require.NoError(t, err)
	assert.Equal(t, contracts.PromptSentFull, out.Invocation.PromptSent)
	assert.True(t, out.Invocation.Fallback)
	chunks := strings.Split(calls, "=====\n")
	require.Len(t, chunks, 3, "two invocations")
	assert.NotContains(t, chunks[0], "build the thing", "the resume gets only the pinned correction")
	assert.Contains(t, chunks[0], "PINNED FIX")
	assert.Contains(t, chunks[1], "build the thing")
	assert.Contains(t, chunks[1], "PINNED FIX")
	assert.Contains(t, chunks[1], "inspect git log and git status")
}

// A resume that fails for another reason before the assistant speaks also
// falls back, and the cost of both invocations is added up.
func TestAgentFallbackAddsUpTheCostOfBothInvocations(t *testing.T) {
	out, err, calls := correction(t, "generic", nil)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(calls, "ARGS "))
	require.NotNil(t, out.Invocation)
	assert.True(t, out.Invocation.Fallback)
	assert.False(t, out.Invocation.SessionLost, "the session existed")
	require.NotNil(t, out.CostUSD)
	assert.InDelta(t, 0.35, *out.CostUSD, 1e-9)
	require.NotNil(t, out.NumTurns)
	assert.Equal(t, 2, *out.NumTurns)
}

// What a new session would not cure never starts one: a single invocation
// and the kind of the failure kept.
func TestAgentResumeThatHitsALimitDoesNotFallBack(t *testing.T) {
	for _, tc := range []struct {
		name, mode, kind string
		enf              *contracts.AgentEnforcement
	}{
		{"time limit", "sleep", "time_limit", &contracts.AgentEnforcement{TimeoutSeconds: 1}},
		{"cost cap", "overbudget", "budget_exhausted", &contracts.AgentEnforcement{MaxBudgetUSD: 0.4}},
		{"usage limit", "limit", "provider_usage_limit", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err, calls := correction(t, tc.mode, func(s *contracts.AgentSpec) { s.Enforcement = tc.enf })
			var de *deliveryError
			require.True(t, errors.As(err, &de), "%v", err)
			assert.Equal(t, tc.kind, de.kind)
			assert.Equal(t, 1, strings.Count(calls, "ARGS "), calls)
			assert.NotContains(t, calls, "--session-id")
		})
	}
}

// The resolver retries a session of an earlier attempt; when it is gone, the
// attempt continues on a new one with the same prompt.
func TestResolverRetryWithALostSessionFallsBack(t *testing.T) {
	i, prep := conflictedStory(t)
	fake, err := filepath.Abs("testdata/fake-resolver.sh")
	require.NoError(t, err)
	calls := filepath.Join(t.TempDir(), "calls")
	cli := filepath.Join(t.TempDir(), "resolver")
	require.NoError(t, os.WriteFile(cli, []byte("#!/bin/sh\necho \"$*\" >> "+calls+"\ncase \"$*\" in *--resume*) echo 'No conversation found with session ID: x' >&2; exit 1 ;; esac\nexec "+fake+" \"$@\"\n"), 0o755))
	t.Setenv("FAKE_RESOLVE", "theirs")
	spec := resolveSpec(i, prep, 2)
	w := &Worker{cfg: Config{Workdir: i.r.workdir, RepoRoot: i.r.clone, ClaudeBin: cli}, hub: NewHub()}
	out, err := w.runResolveConflicts(context.Background(), &contracts.RunnerAction{ID: "wi-retry", Kind: contracts.KindResolveConflicts,
		ExecutionID: "T-1", StepID: "resolve_conflicts", Attempt: 2, Workspace: i.ws(), ResolveConflicts: &spec}, nil)
	require.NoError(t, err)
	require.Equal(t, contracts.OutcomeResolved, out.Outcome, out.Reason+"\n"+out.Diagnostics)
	raw, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "--resume "+spec.SessionID)
	assert.Contains(t, string(raw), "--session-id")
	require.NotNil(t, out.Invocation)
	assert.True(t, out.Invocation.RequestedResume)
	assert.True(t, out.Invocation.Fallback)
	assert.True(t, out.Invocation.SessionLost)
	assert.Equal(t, contracts.PromptSentFull, out.Invocation.PromptSent)
	assert.NotEqual(t, spec.SessionID, out.SessionID, "the attempt ends on the new session")
	require.NotNil(t, out.CostUSD)
	assert.InDelta(t, 0.02, *out.CostUSD, 1e-9)
}
