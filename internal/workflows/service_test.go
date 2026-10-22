package workflows_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/space"
	"dor/internal/store/db"
	"dor/internal/store/storetest"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

const seedFlowID = "01900000-0000-7000-8000-0000000000f1"

// flowJSON is a v3 development flow. The review reuses the prompt of the
// implementer: only its key matters to the service.
func flowJSON(prompt string) json.RawMessage {
	return json.RawMessage(`{"schema_version":3,"policy":"development",
	 "checks":{"unit-tests":{"type":"unit","scope":"unit","required":true},
	           "review":{"type":"review","scope":"unit","required":true}},
	 "unit":[{"id":"implement","kind":"agent","prompt":"` + prompt + `","session":"unit"},
	         {"id":"unit_tests","kind":"tool","tool":"unit-tests","after":["implement"],"check":"unit-tests",
	          "on_fail":{"feedback_to":"implement","max_attempts":2}},
	         {"id":"review","kind":"agent","prompt":"` + prompt + `","output":"findings","after":["unit_tests"],"check":"review",
	          "on_findings":{"feedback_to":"implement","max_attempts":2}}],
	 "final":[{"id":"integrate","kind":"integrate"}],
	 "tools":{"unit-tests":{"command":"go test -json ./...","evaluator":"go-test-json"}}}`)
}

type env struct {
	svc    *workflows.Service
	spaces *space.Service
	q      *db.Queries
	pool   *pgxpool.Pool
}

func newEnv(t *testing.T, auth workflows.Authorizer) env {
	pool := storetest.New(t)
	return env{
		svc:    workflows.New(pool, auth, time.Now, nil),
		spaces: space.New(pool, time.Now, nil),
		q:      db.New(pool),
		pool:   pool,
	}
}

func TestFlowDraftPublishAndImmutability(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	d, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{
		Name: "Mi flujo", Definition: flowJSON("implementer@1"), Layout: json.RawMessage(`{"implement":{"x":1,"y":2}}`),
	})
	require.NoError(t, err)
	assert.True(t, d.HasDraft)
	assert.Zero(t, d.PublishedVersion)
	require.Len(t, d.Versions, 1)
	assert.JSONEq(t, `{"implement":{"x":1,"y":2}}`, string(d.Versions[0].Layout))

	_, err = e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: "mi FLUJO", Definition: flowJSON("implementer@1")})
	assert.ErrorIs(t, err, workflows.ErrConflict, "names are unique per scope, ignoring case")

	// A draft is saved as it comes; publishing validates it.
	_, err = e.svc.SaveWorkflowDraft(ctx, d.ID, contracts.SaveFlowDraftRequest{Definition: json.RawMessage(`{"schema_version":2,"unit":[]}`)})
	require.NoError(t, err)
	_, err = e.svc.PublishWorkflow(ctx, d.ID)
	var invalid *workflows.InvalidWorkflowError
	require.ErrorAs(t, err, &invalid)
	assert.ErrorIs(t, err, workflows.ErrInvalid)
	assert.NotEmpty(t, invalid.Issues)

	_, err = e.svc.SaveWorkflowDraft(ctx, d.ID, contracts.SaveFlowDraftRequest{Definition: flowJSON("implementer@1")})
	require.NoError(t, err)
	v, err := e.svc.PublishWorkflow(ctx, d.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, v.Version)
	assert.Equal(t, contracts.VersionPublished, v.Status)
	assert.True(t, v.HasTests)
	assert.Equal(t, "development", v.Policy)

	_, err = e.svc.PublishWorkflow(ctx, d.ID)
	assert.ErrorIs(t, err, workflows.ErrConflict, "nothing left to publish")

	// Editing after publishing opens version 2 as a draft; v1 is untouched.
	got, err := e.svc.SaveWorkflowDraft(ctx, d.ID, contracts.SaveFlowDraftRequest{Definition: flowJSON("implementer@1")})
	require.NoError(t, err)
	assert.Equal(t, 2, got.Version)
	assert.Equal(t, contracts.VersionDraft, got.Status)
	_, err = e.svc.DuplicateWorkflowVersion(ctx, d.ID, 1)
	assert.ErrorIs(t, err, workflows.ErrConflict, "a draft is never overwritten by a duplicate")
	require.NoError(t, e.svc.DiscardWorkflowDraft(ctx, d.ID))
	dup, err := e.svc.DuplicateWorkflowVersion(ctx, d.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, 2, dup.Version)
}

// flowV2JSON is the v2 equivalent of flowJSON: tasks that pinned one keep
// running, but it is never published again.
const flowV2JSON = `{"schema_version":2,
 "unit":[{"id":"implement","kind":"agent","prompt":"implementer@1","session":"unit"},
         {"id":"unit_tests","kind":"tool","tool":"unit-tests","after":["implement"],
          "on_fail":{"feedback_to":"implement","max_attempts":2}}],
 "final":[{"id":"integrate","kind":"integrate"}],
 "tools":{"unit-tests":{"command":"go test -json ./...","evaluator":"go-test-json"}}}`

func TestPublishingNeedsSchemaV3(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	d, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: "Antiguo", Definition: json.RawMessage(flowV2JSON)})
	require.NoError(t, err, "a v2 draft is saved as it comes")
	_, err = e.svc.PublishWorkflow(ctx, d.ID)
	var invalid *workflows.InvalidWorkflowError
	require.ErrorAs(t, err, &invalid)
	require.Len(t, invalid.Issues, 1)
	assert.Equal(t, "schema_not_publishable", invalid.Issues[0].Code)

	// The published v2 seed stays visible and can be duplicated to migrate it.
	seed, err := e.svc.GetWorkflow(ctx, seedFlowID)
	require.NoError(t, err)
	assert.Equal(t, 3, seed.PublishedVersion, "the v4 seed is the current version")
	assert.Equal(t, "development", seed.Policy)
	dup, err := e.svc.DuplicateWorkflowVersion(ctx, seedFlowID, 1)
	require.NoError(t, err)
	assert.Equal(t, contracts.VersionDraft, dup.Status)
	_, err = e.svc.PublishWorkflow(ctx, seedFlowID)
	require.ErrorAs(t, err, &invalid, "the duplicate is v2 until it is migrated")

	// A legacy profile is only derived.
	legacy := strings.Replace(string(flowJSON("implementer@1")), `"policy":"development"`, `"policy":"legacy"`, 1)
	res, err := e.svc.ValidateDefinition(ctx, json.RawMessage(legacy))
	require.NoError(t, err)
	assert.False(t, res.Valid)
	assert.Equal(t, []contracts.FlowIssue{{Code: "schema_not_publishable", Detail: res.Issues[0].Detail}}, res.Issues)

	// A skippable required check is located on its step and check.
	skippable := strings.Replace(string(flowJSON("implementer@1")), `"check":"unit-tests",`, `"check":"unit-tests","optional":true,`, 1)
	res, err = e.svc.ValidateDefinition(ctx, json.RawMessage(skippable))
	require.NoError(t, err)
	require.Len(t, res.Issues, 1)
	assert.Equal(t, contracts.FlowIssue{StepID: "unit_tests", Check: "unit-tests", Code: "check_skippable", Detail: res.Issues[0].Detail}, res.Issues[0])
	assert.Equal(t, "development", res.Policy)
}

func TestValidateReportsIssuesByStepAndChecksPrompts(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	ok, err := e.svc.ValidateDefinition(ctx, flowJSON("implementer@1"))
	require.NoError(t, err)
	assert.True(t, ok.Valid)
	assert.True(t, ok.HasTests)
	assert.Empty(t, ok.Issues)

	missing, err := e.svc.ValidateDefinition(ctx, flowJSON("ghost@3"))
	require.NoError(t, err)
	assert.False(t, missing.Valid)
	assert.Contains(t, missing.Issues, contracts.FlowIssue{StepID: "implement", Code: "unknown_prompt", Detail: "prompt ghost@3 does not exist"})

	_, err = e.svc.CreateSkill(ctx, contracts.CreatePromptRequest{Key: "style", Name: "Estilo", Role: "style", Content: "Fix style of {{unit.spec}}"})
	require.NoError(t, err)
	draft, err := e.svc.ValidateDefinition(ctx, flowJSON("style@1"))
	require.NoError(t, err)
	assert.Equal(t, "unpublished_prompt", draft.Issues[0].Code)

	bad, err := e.svc.ValidateDefinition(ctx, json.RawMessage(`{"schema_version":2,"unit":[{"id":"x","kind":"tool","tool":"nope"}],"surprise":1}`))
	require.NoError(t, err)
	assert.Equal(t, "invalid_definition", bad.Issues[0].Code, "unknown fields are rejected by the strict parse")

	unknownTool, err := e.svc.ValidateDefinition(ctx, json.RawMessage(`{"schema_version":2,"unit":[{"id":"x","kind":"tool","tool":"nope"}]}`))
	require.NoError(t, err)
	assert.Equal(t, "x", unknownTool.Issues[0].StepID)
	assert.Equal(t, "unknown_tool", unknownTool.Issues[0].Code)
}

func TestPromptLifecycleAndRender(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	seed, err := e.svc.GetSkill(ctx, "implementer")
	require.NoError(t, err)
	require.Len(t, seed.Versions, 2, "v1 and the one in the agile vocabulary")
	assert.Equal(t, 2, seed.PublishedVersion)
	assert.Contains(t, seed.Versions[0].Content, "{{unit.index}}")
	assert.Contains(t, seed.Versions[1].Content, "{{task.index}}")
	assert.Equal(t, workflows.Hash(seed.Versions[1].Content), seed.Versions[1].Sha256)
	assert.Empty(t, workflows.UnknownVariables(seed.Versions[0].Content), "the seeded prompts only use known variables")
	assert.Empty(t, workflows.UnknownVariables(seed.Versions[1].Content), "the seeded prompts only use known variables")

	_, err = e.svc.CreateSkill(ctx, contracts.CreatePromptRequest{Key: "Bad Key", Name: "x", Role: "x", Content: "x"})
	assert.ErrorIs(t, err, workflows.ErrInvalid)

	_, err = e.svc.CreateSkill(ctx, contracts.CreatePromptRequest{Key: "reviewer", Name: "Adversario", Role: "adversary", Content: "Review {{typo}}", OutputSchema: `{"type":"object"}`})
	require.NoError(t, err)
	_, err = e.svc.PublishSkill(ctx, "reviewer")
	assert.ErrorIs(t, err, workflows.ErrInvalid, "unknown variables do not publish")

	_, err = e.svc.SaveSkillDraft(ctx, "reviewer", contracts.SavePromptDraftRequest{Content: "Review {{unit.spec}} against {{diagnostics}}", OutputSchema: "[1]"})
	assert.ErrorIs(t, err, workflows.ErrInvalid, "the schema must be an object")
	_, err = e.svc.SaveSkillDraft(ctx, "reviewer", contracts.SavePromptDraftRequest{Content: "Review {{unit.spec}} against {{diagnostics}}", OutputSchema: `{"type":"object"}`})
	require.NoError(t, err)

	_, err = e.svc.RenderRef(ctx, "reviewer@1", nil, false)
	assert.ErrorIs(t, err, workflows.ErrInvalid, "only published versions run")

	pub, err := e.svc.PublishSkill(ctx, "reviewer")
	require.NoError(t, err)
	assert.Equal(t, 1, pub.Version)
	assert.Equal(t, `{"type":"object"}`, pub.OutputSchema)

	r, err := e.svc.RenderRef(ctx, "reviewer@1", map[string]string{"unit.spec": "do X"}, false)
	require.NoError(t, err)
	assert.Equal(t, "Review do X against ", r.Text)
	assert.Equal(t, []string{"diagnostics"}, r.Missing)
	assert.Equal(t, pub.Sha256, r.Sha256, "the run records the hash of the template")

	// Editing opens v2; v1 keeps its text and hash.
	v2, err := e.svc.SaveSkillDraft(ctx, "reviewer", contracts.SavePromptDraftRequest{Content: "Stricter review of {{unit.spec}}"})
	require.NoError(t, err)
	assert.Equal(t, 2, v2.Version)
	again, err := e.svc.RenderRef(ctx, "reviewer@1", map[string]string{"unit.spec": "do X"}, false)
	require.NoError(t, err)
	assert.Equal(t, r, again)
	_, err = e.svc.DuplicateSkillVersion(ctx, "reviewer", 1)
	assert.ErrorIs(t, err, workflows.ErrConflict)

	_, err = e.svc.RenderRef(ctx, "ghost@1", nil, false)
	assert.ErrorIs(t, err, workflows.ErrNotFound)
	_, err = e.svc.RenderRef(ctx, "reviewer", nil, false)
	assert.ErrorIs(t, err, workflows.ErrInvalid, "the version is mandatory")
}

func TestResolutionIdeaOverNotebookOverGlobal(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	mk := func(parent *string, name string) string {
		t.Helper()
		sp, err := e.spaces.Create(ctx, contracts.CreateSpaceRequest{ParentID: parent, Type: "project", Name: name})
		require.NoError(t, err)
		return sp.ID
	}
	publish := func(name string, spaceID *string) string {
		t.Helper()
		d, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: name, SpaceID: spaceID, Definition: flowJSON("implementer@1")})
		require.NoError(t, err)
		_, err = e.svc.PublishWorkflow(ctx, d.ID)
		require.NoError(t, err)
		return d.ID
	}
	parent := mk(nil, "Padre")
	child := mk(&parent, "Hija")
	other := mk(nil, "Otra")

	g, err := e.svc.ResolveSpace(ctx, child)
	require.NoError(t, err)
	assert.Equal(t, contracts.ResolvedFlow{FlowID: seedFlowID, Name: "Por defecto", Version: 3, Source: contracts.FlowSourceGlobal, HasTests: true, Policy: "development", Runnable: true}, g)

	pf := publish("Del padre", &parent)
	require.NoError(t, e.svc.SetSpaceWorkflow(ctx, parent, &pf))
	r, err := e.svc.ResolveSpace(ctx, child)
	require.NoError(t, err)
	assert.Equal(t, contracts.ResolvedFlow{FlowID: pf, Name: "Del padre", Version: 1, Source: contracts.FlowSourceSpace, SourceSpaceID: parent, HasTests: true, Policy: "development", Runnable: true}, r, "children inherit")

	cf := publish("De la hija", &child)
	require.NoError(t, e.svc.SetSpaceWorkflow(ctx, child, &cf))
	r, _ = e.svc.ResolveSpace(ctx, child)
	assert.Equal(t, cf, r.FlowID, "the closest notebook wins")
	r, _ = e.svc.ResolveSpace(ctx, other)
	assert.Equal(t, seedFlowID, r.FlowID, "an unrelated notebook keeps the global default")

	// A notebook flow cannot be chosen from outside its subtree.
	assert.ErrorIs(t, e.svc.SetSpaceWorkflow(ctx, other, &cf), workflows.ErrInvalid)
	assert.ErrorIs(t, e.svc.SetSpaceWorkflow(ctx, parent, &cf), workflows.ErrInvalid, "nor from an ancestor")

	// A flow without a published version cannot be chosen.
	draftOnly, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: "Borrador", Definition: flowJSON("implementer@1")})
	require.NoError(t, err)
	assert.ErrorIs(t, e.svc.SetSpaceWorkflow(ctx, child, &draftOnly.ID), workflows.ErrInvalid)

	// The idea overrides everything.
	idea := newIdea(t, e, child)
	r, err = e.svc.ResolveStory(ctx, idea)
	require.NoError(t, err)
	assert.Equal(t, cf, r.FlowID)
	gf := publish("Global alternativo", nil)
	require.NoError(t, e.svc.SetStoryWorkflow(ctx, idea, &gf))
	r, _ = e.svc.ResolveStory(ctx, idea)
	assert.Equal(t, contracts.ResolvedFlow{FlowID: gf, Name: "Global alternativo", Version: 1, Source: contracts.FlowSourceStory, HasTests: true, Policy: "development", Runnable: true}, r)
	require.NoError(t, e.svc.SetStoryWorkflow(ctx, idea, nil))
	r, _ = e.svc.ResolveStory(ctx, idea)
	assert.Equal(t, cf, r.FlowID, "clearing the override goes back to the notebook")

	// The pin follows the latest published version.
	_, err = e.svc.SaveWorkflowDraft(ctx, cf, contracts.SaveFlowDraftRequest{Definition: flowJSON("implementer@1")})
	require.NoError(t, err)
	r, _ = e.svc.ResolveStory(ctx, idea)
	assert.Equal(t, 1, r.Version, "a draft is never resolved")
	_, err = e.svc.PublishWorkflow(ctx, cf)
	require.NoError(t, err)
	r, _ = e.svc.ResolveStory(ctx, idea)
	assert.Equal(t, 2, r.Version)

	// Another global default.
	require.NoError(t, e.svc.SetGlobalDefault(ctx, gf))
	r, _ = e.svc.ResolveSpace(ctx, other)
	assert.Equal(t, gf, r.FlowID)
	assert.ErrorIs(t, e.svc.SetGlobalDefault(ctx, cf), workflows.ErrInvalid, "only global flows")

	list, err := e.svc.ListWorkflows(ctx, child)
	require.NoError(t, err)
	names := []string{}
	for _, f := range list {
		names = append(names, f.Name)
	}
	assert.ElementsMatch(t, []string{"Por defecto", "Del padre", "De la hija", "Borrador", "Global alternativo"}, names)
	list, _ = e.svc.ListWorkflows(ctx, other)
	assert.Len(t, list, 3, "global flows only")

	_, err = e.svc.ResolveStory(ctx, "01900000-0000-7000-8000-00000000dead")
	assert.ErrorIs(t, err, workflows.ErrNotFound)
}

func TestAuthorizerGatesEdits(t *testing.T) {
	deny := func(_ context.Context, a workflows.Action, _ string) error {
		if a == workflows.ActionEditFlow || a == workflows.ActionEditPrompt || a == workflows.ActionAssignFlow || a == workflows.ActionGlobalFlow {
			return workflows.ErrForbidden
		}
		return nil
	}
	e := newEnv(t, deny)
	ctx := context.Background()
	_, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: "x", Definition: flowJSON("implementer@1")})
	assert.True(t, errors.Is(err, workflows.ErrForbidden))
	_, err = e.svc.CreateSkill(ctx, contracts.CreatePromptRequest{Key: "x", Name: "x", Role: "x", Content: "x"})
	assert.ErrorIs(t, err, workflows.ErrForbidden)
	_, err = e.svc.PublishWorkflow(ctx, seedFlowID)
	assert.ErrorIs(t, err, workflows.ErrForbidden)
	assert.ErrorIs(t, e.svc.SetGlobalDefault(ctx, seedFlowID), workflows.ErrForbidden)
	_, err = e.svc.ListWorkflows(ctx, "")
	assert.NoError(t, err, "reading is not gated")
}

func newIdea(t *testing.T, e env, spaceID string) string {
	t.Helper()
	id := "01900000-0000-7000-8000-0000000000a1"
	require.NoError(t, e.q.InsertStory(context.Background(), db.InsertStoryParams{
		ID: id, Title: "idea", Status: "DRAFT", RepoPath: "/tmp/r", Branch: "forge/x", RoundMode: "resume", MaxRounds: 1,
		SpaceID: spaceID, Now: time.Now(),
	}))
	return id
}

func TestPublishedVersionsAreImmutableInTheDatabase(t *testing.T) {
	pool := storetest.New(t)
	_, err := pool.Exec(context.Background(), `UPDATE workflow_versions SET layout_json = '{}' WHERE workflow_id = $1`, seedFlowID)
	require.Error(t, err)
	_, err = pool.Exec(context.Background(), `UPDATE skill_versions SET published_at = now() WHERE key = 'implementer'`)
	require.Error(t, err)
}

// flowV4JSON is flowJSON for the idea branch lifecycle: the unit is
// published into the idea branch and the idea finalized, never integrated.
func flowV4JSON(prompt string) json.RawMessage {
	def := strings.Replace(string(flowJSON(prompt)), `"schema_version":3`, `"schema_version":4`, 1)
	return json.RawMessage(strings.Replace(def, `"final":[{"id":"integrate","kind":"integrate"}]`, `"final":[{"id":"finalize","kind":"finalize_idea"}]`, 1))
}

// A v4 flow validates, publishes and resolves as runnable; integrate is not
// a v4 step.
func TestSchemaV4PublishesAndRuns(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	res, err := e.svc.ValidateDefinition(ctx, flowV4JSON("implementer@1"))
	require.NoError(t, err)
	assert.True(t, res.Valid, "%v", res.Issues)
	assert.Equal(t, "development", res.Policy)
	assert.True(t, res.HasTests)

	withIntegrate := strings.Replace(string(flowJSON("implementer@1")), `"schema_version":3`, `"schema_version":4`, 1)
	res, err = e.svc.ValidateDefinition(ctx, json.RawMessage(withIntegrate))
	require.NoError(t, err)
	assert.False(t, res.Valid)
	assert.Equal(t, []contracts.FlowIssue{{StepID: "integrate", Code: "integrate_removed", Detail: res.Issues[0].Detail}}, res.Issues)

	f, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: "Por idea", Definition: flowV4JSON("implementer@1")})
	require.NoError(t, err)
	_, err = e.svc.PublishWorkflow(ctx, f.ID)
	require.NoError(t, err)
	idea := newIdea(t, e, space.PersonalID)
	require.NoError(t, e.svc.SetStoryWorkflow(ctx, idea, &f.ID))
	r, err := e.svc.ResolveStory(ctx, idea)
	require.NoError(t, err)
	assert.Equal(t, contracts.ResolvedFlow{FlowID: f.ID, Name: "Por idea", Version: 1, Source: contracts.FlowSourceStory, HasTests: true, Policy: "development", Runnable: true}, r)

	d, err := e.svc.CreateWorkflow(ctx, contracts.CreateFlowRequest{Name: "Por idea con integrate", Definition: json.RawMessage(withIntegrate)})
	require.NoError(t, err)
	_, err = e.svc.PublishWorkflow(ctx, d.ID)
	var invalid *workflows.InvalidWorkflowError
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, "integrate_removed", invalid.Issues[0].Code)
}

// The gates of a v4 flow are validated and their issues located on the
// gate; the default flow seeds its gates.
func TestSchemaV4Gates(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	withGates := func(gates string) json.RawMessage {
		return json.RawMessage(strings.Replace(string(flowV4JSON("implementer@1")), `"policy":"development",`, `"policy":"development","gates":`+gates+`,`, 1))
	}
	res, err := e.svc.ValidateDefinition(ctx, withGates(`{"publish_unit":{"check_types":["unit"],"allow_urgent_skip":true}}`))
	require.NoError(t, err)
	assert.True(t, res.Valid, "%v", res.Issues)

	res, err = e.svc.ValidateDefinition(ctx, withGates(`{"integration":{"check_types":["system"]}}`))
	require.NoError(t, err)
	assert.False(t, res.Valid)
	require.Len(t, res.Issues, 1)
	assert.Equal(t, contracts.FlowIssue{Gate: "integration", Code: "gate_type_not_produced", Detail: res.Issues[0].Detail}, res.Issues[0])

	def, err := e.svc.Definition(ctx, seedFlowID, 3)
	require.NoError(t, err)
	require.NotNil(t, def.Gates)
	assert.Equal(t, []string{"unit"}, def.Gates.PublishTask.CheckTypes)
	assert.True(t, def.Gates.PublishTask.AllowUrgentSkip)
}
