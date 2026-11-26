package workflows_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/space"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

// A flow whose current version is v2 resolves as not runnable and cannot be
// pinned by a new task.
func TestV2FlowIsNotRunnable(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	idea := newIdea(t, e, space.PersonalID)
	const v2ID = "01900000-0000-7000-8000-0000000000f9"
	_, err := e.pool.Exec(ctx, `INSERT INTO workflows (id, name) VALUES ($1, 'Antiguo')`, v2ID)
	require.NoError(t, err)
	_, err = e.pool.Exec(ctx, `INSERT INTO workflow_versions (workflow_id, version, status, definition_json, published_at)
		VALUES ($1, 1, 'published', $2::jsonb, now())`, v2ID, flowV2JSON)
	require.NoError(t, err)
	require.NoError(t, e.svc.SetStoryWorkflow(ctx, idea, &[]string{v2ID}[0]))

	res, err := e.svc.ResolveStory(ctx, idea)
	require.NoError(t, err)
	assert.False(t, res.Runnable)
	assert.Equal(t, "legacy", res.Policy)
	assert.Equal(t, "the flow Antiguo@1 is v2; publish a v5 version", res.NotRunnableReason)

	_, err = e.svc.PinStoryWorkflow(ctx, idea)
	assert.ErrorIs(t, err, workflows.ErrNotRunnable)

	// The global default is the v3 seed and runs.
	g, err := e.svc.ResolveSpace(ctx, space.PersonalID)
	require.NoError(t, err)
	assert.True(t, g.Runnable)
	assert.Empty(t, g.NotRunnableReason)
}

// The pin of an idea carries the definition of the resolved version and the
// text of its prompts, with the latest published "-fix" prompt that resumes
// each agent step.
func TestPinIdeaFlow(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	idea := newIdea(t, e, space.PersonalID)

	ref, err := e.svc.PinStoryWorkflow(ctx, idea)
	require.NoError(t, err)
	assert.Equal(t, seedFlowID, ref.FlowID)
	assert.Equal(t, "Por defecto", ref.Name)
	assert.Equal(t, 3, ref.Version, "the v4 seed is the current version")
	assert.Contains(t, string(ref.Definition), `"unit-tests"`)
	require.Len(t, ref.Prompts, 3)
	assert.Equal(t, "implementer@1", ref.Prompts[0].Ref)
	assert.Empty(t, ref.Prompts[0].ResumeOf)
	assert.Equal(t, workflows.Hash(ref.Prompts[0].Content), ref.Prompts[0].Sha256)
	assert.Contains(t, ref.Prompts[0].Content, "{{handoff_path}}")
	assert.Equal(t, contracts.PinnedPrompt{Ref: "implementer-fix@2", ResumeOf: "implementer@1", Sha256: ref.Prompts[1].Sha256, Content: ref.Prompts[1].Content}, ref.Prompts[1])
	assert.Equal(t, "adversary@1", ref.Prompts[2].Ref, "the reviewer is pinned too")
	assert.Empty(t, ref.Prompts[2].ResumeOf)

	// A newer published resume prompt is pinned; a draft is not.
	_, err = e.svc.SaveSkillDraft(ctx, "implementer-fix", contracts.SavePromptDraftRequest{Content: "Fix it: {{diagnostics}}"})
	require.NoError(t, err)
	ref, _ = e.svc.PinStoryWorkflow(ctx, idea)
	assert.Equal(t, "implementer-fix@2", ref.Prompts[1].Ref)
	_, err = e.svc.PublishSkill(ctx, "implementer-fix")
	require.NoError(t, err)
	ref, _ = e.svc.PinStoryWorkflow(ctx, idea)
	assert.Equal(t, "implementer-fix@3", ref.Prompts[1].Ref)
	assert.Equal(t, "Fix it: {{diagnostics}}", ref.Prompts[1].Content)

	// A prompt without a "-fix" companion is pinned alone.
	_, err = e.svc.CreateSkill(ctx, contracts.CreatePromptRequest{Key: "solo", Name: "Solo", Role: "implementer", Content: "Do {{unit.spec}}"})
	require.NoError(t, err)
	_, err = e.svc.PublishSkill(ctx, "solo")
	require.NoError(t, err)
	f, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: "Solo", Definition: flowJSON("solo@1")})
	require.NoError(t, err)
	_, err = e.svc.PublishWorkflow(ctx, f.ID)
	require.NoError(t, err)
	require.NoError(t, e.svc.SetStoryWorkflow(ctx, idea, &f.ID))
	ref, err = e.svc.PinStoryWorkflow(ctx, idea)
	require.NoError(t, err)
	assert.Equal(t, f.ID, ref.FlowID)
	assert.Equal(t, []contracts.PinnedPrompt{{Ref: "solo@1", Sha256: workflows.Hash("Do {{unit.spec}}"), Content: "Do {{unit.spec}}"}}, ref.Prompts)
}
