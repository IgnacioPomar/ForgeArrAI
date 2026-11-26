package planning_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/registry"
	"dor/internal/work"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

// resolverCaps can run the conflict resolver with its default model.
var resolverCaps = append([]string{contracts.CapabilityStoryBranches, "implement:claude/" + registry.ConflictResolver.DefaultModel}, implementCaps...)

// claimResolver leases the next attempt of the conflict resolver.
func (e *implEnv) claimResolver() (*work.Lease, contracts.ResolveConflictsSpec) {
	e.t.Helper()
	lease, err := e.queue.ClaimFor(e.ctx, "runner-1", resolverCaps)
	require.NoError(e.t, err)
	require.Equal(e.t, contracts.KindResolveConflicts, lease.Kind)
	var action contracts.RunnerAction
	require.NoError(e.t, json.Unmarshal(lease.Payload, &action))
	require.NotNil(e.t, action.ResolveConflicts)
	return lease, *action.ResolveConflicts
}

// A merge in conflict goes to the conflict resolver, with the model of its
// role in the registry fixed in the task; binary conflicts wait for a
// person, whose decision the resolver follows. The operation stays
// resolving, the idea integrating, and the merge report says why it waits.
func TestTheConflictResolverOfAnIntegration(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, StoryTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "2 conflictos", Conflicts: []contracts.IntegrationConflict{{Path: "a.go", Kind: contracts.ConflictContent, Code: "UU"},
			{Path: "logo.png", Kind: contracts.ConflictBinary, Code: "UU"}}})

	got, err := e.svc.IntegrationOperation(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpResolving, got.Status)
	assert.Contains(t, got.Reason, "binary conflicts (logo.png)")
	assert.Equal(t, contracts.StoryIntegrating, e.get(story.ID).Status)
	report, err := e.svc.MergeReport(e.ctx, "MR-"+op.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.MergeOutcomePaused, report.Outcome)
	assert.Contains(t, report.ContentMD, "## Resolución de conflictos")
	assert.Contains(t, report.ContentMD, "- **Modelo:** `"+registry.ConflictResolver.DefaultModel+"`")
	assert.Contains(t, report.ContentMD, "- **En pausa:** conflictos binarios: una persona decide qué versión gana")
	_, err = e.queue.ClaimFor(e.ctx, "runner-1", resolverCaps)
	require.ErrorIs(t, err, work.ErrNoWork, "no agent decides a binary conflict on its own")

	_, err = e.svc.RespondIntegration(e.ctx, story.ID, op.ID, contracts.IntegrationResponse{Decision: contracts.ResolutionRetry})
	assert.ErrorIs(t, err, planning.ErrInvalid, "it says which version wins")
	_, err = e.svc.RespondIntegration(e.ctx, story.ID, op.ID, contracts.IntegrationResponse{Decision: contracts.ResolutionAcceptAttempt, By: "ana"})
	assert.ErrorIs(t, err, planning.ErrInvalid, "no attempt committed a resolution to accept")
	_, err = e.svc.RespondIntegration(e.ctx, "I-other", op.ID, contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Note: "x"})
	assert.ErrorIs(t, err, planning.ErrNotFound)
	got, err = e.svc.RespondIntegration(e.ctx, story.ID, op.ID, contracts.IntegrationResponse{Decision: contracts.ResolutionRetry,
		Note: "keep the logo of master", By: "ana"})
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpResolving, got.Status)

	lease, resolve := e.claimResolver()
	assert.Equal(t, registry.ConflictResolver.DefaultModel, resolve.Model, "the model of the role, fixed in the task")
	assert.Equal(t, contracts.RoleConflictResolver, resolve.Role)
	assert.Empty(t, resolve.Prompt, "without flows the runner builds its prompt")
	assert.Equal(t, []string{"keep the logo of master"}, resolve.HumanDecisions)
	assert.Equal(t, "m0ved0000000", resolve.TargetTip)
	e.complete(lease, contracts.ResolveConflictsOutput{Outcome: contracts.OutcomeNeedsHuman, NeedsHuman: &contracts.NeedsHuman{Questions: []string{"Which timeout?"}}})
	report, err = e.svc.MergeReport(e.ctx, "MR-"+op.ID)
	require.NoError(t, err)
	assert.Contains(t, report.ContentMD, "el agente considera ambigua la resolución y pregunta")
	assert.Contains(t, report.ContentMD, "  - Which timeout?")
	assert.Contains(t, report.ContentMD, "**Decisión de una persona** (retry, ana,")

	_, err = e.svc.CancelIntegration(e.ctx, story.ID, op.ID)
	require.NoError(t, err)
	_, err = e.svc.RespondIntegration(e.ctx, story.ID, op.ID, contracts.IntegrationResponse{Decision: contracts.ResolutionRetry, Note: "x"})
	assert.ErrorIs(t, err, planning.ErrConflict, "a cancelled operation waits for nobody")
	assert.Equal(t, contracts.StoryReadyToIntegrate, e.get(story.ID).Status)
}

// With flows, the resolver of a task with a branch per idea runs the latest
// published prompt conflict-resolver@2, pinned when the task is created.
// P3.prompt: @1 stays published for the tasks that pinned it.
func TestTheConflictResolverPromptIsPinned(t *testing.T) {
	e := setupImpl(t)
	flowSvc := workflows.New(e.pool, nil, time.Now, nil)
	p, err := flowSvc.PinSkill(e.ctx, registry.ConflictResolver.Prompt)
	require.NoError(t, err)
	assert.Equal(t, "conflict-resolver@2", p.Ref)
	assert.Equal(t, workflows.Hash(p.Content), p.Sha256)
	assert.Contains(t, p.Content, "{{merge_context}}")
	assert.Contains(t, p.Content, "Do NOT commit")
	assert.Contains(t, p.Content, "the build and the tests of the packages you touched only")
	assert.Contains(t, p.Content, "the gate of the integration runs the full suite")
	old, err := flowSvc.PinSkill(e.ctx, "conflict-resolver@1")
	require.NoError(t, err)
	assert.Equal(t, "conflict-resolver@1", old.Ref)
	assert.NotEqual(t, old.Sha256, p.Sha256, "the v2 text differs from the v1 text")
	assert.Empty(t, workflows.UnknownVariables(p.Content), "the seeded prompt only uses known variables")
	detail, err := flowSvc.GetSkill(e.ctx, "conflict-resolver")
	require.NoError(t, err)
	assert.Equal(t, contracts.RoleConflictResolver, detail.Role)
	_, err = flowSvc.PinSkill(e.ctx, "conflict-resolver@9")
	assert.ErrorIs(t, err, workflows.ErrConflict)
}

// F3.manual: the decision adopt_manual reaches the circuit with the commit and
// the branch the person gave (and who they are), in any pause (here binary
// conflicts, before any attempt): without either it is an invalid request, and
// otherwise the runner that holds the branches is asked to verify the merge.
func TestAPersonAdoptsAManualResolutionThroughPlanning(t *testing.T) {
	e := setupImpl(t)
	story, _ := e.readyStory()
	op, err := e.svc.PrepareIntegration(e.ctx, story.ID, "")
	require.NoError(t, err)
	lease, spec := e.claimPrepare()
	e.complete(lease, contracts.IntegrationPrepareOutput{Outcome: contracts.OutcomeConflicts, CandidateRef: spec.CandidateRef, StoryTip: "abc123def456",
		TargetTip: "m0ved0000000", Reason: "conflictos", Conflicts: []contracts.IntegrationConflict{{Path: "logo.png", Kind: contracts.ConflictBinary, Code: "UU"}}})

	for _, resp := range []contracts.IntegrationResponse{
		{Decision: contracts.ResolutionAdoptManual, By: "ana", Branch: "ana/merge"},
		{Decision: contracts.ResolutionAdoptManual, By: "ana", Commit: "abc1234"},
		{Decision: contracts.ResolutionAdoptManual, By: "ana", Commit: " ", Branch: "ana/merge"},
	} {
		_, err = e.svc.RespondIntegration(e.ctx, story.ID, op.ID, resp)
		assert.ErrorIs(t, err, planning.ErrInvalid, "%+v", resp)
	}
	_, err = e.queue.ClaimFor(e.ctx, "runner-1", resolverCaps)
	require.ErrorIs(t, err, work.ErrNoWork, "an invalid decision starts nothing")

	got, err := e.svc.RespondIntegration(e.ctx, story.ID, op.ID, contracts.IntegrationResponse{Decision: contracts.ResolutionAdoptManual,
		By: "ana", Commit: "abc1234", Branch: "ana/merge"})
	require.NoError(t, err)
	assert.Equal(t, contracts.IntegrationOpResolving, got.Status)

	claimed, err := e.queue.ClaimFor(e.ctx, "runner-1", resolverCaps)
	require.NoError(t, err)
	require.Equal(t, contracts.KindIntegrationAdopt, claimed.Kind)
	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(claimed.Payload, &action))
	require.NotNil(t, action.IntegrationAdopt)
	assert.Equal(t, "abc1234", action.IntegrationAdopt.Commit)
	assert.Equal(t, "ana/merge", action.IntegrationAdopt.Branch)
	assert.Equal(t, "ana", action.IntegrationAdopt.By)
	assert.Equal(t, "m0ved0000000", action.IntegrationAdopt.TargetTip)
	assert.Equal(t, "abc123def456", action.IntegrationAdopt.StoryTip)
	assert.Equal(t, "logo.png", action.IntegrationAdopt.Conflicts[0].Path)
}
