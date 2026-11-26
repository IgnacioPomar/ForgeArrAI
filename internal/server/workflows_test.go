package server_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/server"
	"dor/internal/space"
	"dor/internal/store/storetest"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

func flowsHandler(t *testing.T) http.Handler {
	pool := storetest.New(t)
	return server.NewHandler(server.Deps{
		Spaces:       space.New(pool, time.Now, nil),
		Flows:        workflows.New(pool, nil, time.Now, nil),
		NewRequestID: func() string { return "req-1" },
	})
}

const flowBody = `{"schema_version":3,"policy":"development",
 "checks":{"unit-tests":{"type":"unit","scope":"unit","required":true},"review":{"type":"review","scope":"unit","required":true}},
 "unit":[{"id":"implement","kind":"agent","prompt":"implementer@1","session":"unit"},
         {"id":"unit_tests","kind":"tool","tool":"unit-tests","after":["implement"],"check":"unit-tests","on_fail":{"feedback_to":"implement","max_attempts":3}},
         {"id":"review","kind":"agent","prompt":"implementer@1","output":"findings","after":["unit_tests"],"check":"review"}],
 "final":[{"id":"integrate","kind":"integrate"}],
 "tools":{"unit-tests":{"command":"go test -json ./...","evaluator":"go-test-json"}}}`

func TestFlowsAPINotConfigured(t *testing.T) {
	h := server.NewHandler(server.Deps{})
	assert.Equal(t, http.StatusNotImplemented, do(t, h, http.MethodGet, "/api/v1/workflows", "", nil).Code)
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/api/v1/meta/skill-variables", "", nil).Code, "the variables need no database")
}

func TestFlowsAPI(t *testing.T) {
	h := flowsHandler(t)

	// Live validation: problems come back by step with 200.
	rec := do(t, h, http.MethodPost, "/api/v1/workflows/validate", `{"definition":{"schema_version":2,"unit":[{"id":"t","kind":"tool","tool":"missing"}]}}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	v := decodeAs[contracts.ValidateFlowResponse](t, rec.Body.Bytes())
	assert.False(t, v.Valid)
	require.NotEmpty(t, v.Issues)
	assert.Equal(t, "t", v.Issues[0].StepID)
	assert.Equal(t, "unknown_tool", v.Issues[0].Code)

	rec = do(t, h, http.MethodPost, "/api/v1/workflows/validate", `{"definition":`+flowBody+`}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	v = decodeAs[contracts.ValidateFlowResponse](t, rec.Body.Bytes())
	assert.True(t, v.Valid)
	assert.True(t, v.HasTests)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPost, "/api/v1/workflows/validate", `{"nope":1}`, nil).Code)

	// Create, edit, publish.
	rec = do(t, h, http.MethodPost, "/api/v1/workflows", `{"name":"Mio","definition":{"schema_version":2,"unit":[]}}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	d := decodeAs[contracts.FlowDetail](t, rec.Body.Bytes())
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/v1/workflows", `{"name":"mio","definition":{}}`, nil).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPost, "/api/v1/workflows", `{"name":"","definition":{}}`, nil).Code)

	rec = do(t, h, http.MethodPost, "/api/v1/workflows/"+d.ID+"/publish", "", nil)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	ve := decodeAs[contracts.FlowValidationError](t, rec.Body.Bytes())
	assert.Equal(t, server.CodeInvalidFlow, ve.Code)
	assert.NotEmpty(t, ve.Issues)

	rec = do(t, h, http.MethodPut, "/api/v1/workflows/"+d.ID+"/draft", `{"definition":`+flowBody+`,"layout":{"implement":{"x":0,"y":0}}}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = do(t, h, http.MethodPost, "/api/v1/workflows/"+d.ID+"/publish", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	pub := decodeAs[contracts.FlowVersionView](t, rec.Body.Bytes())
	assert.Equal(t, 1, pub.Version)

	rec = do(t, h, http.MethodGet, "/api/v1/workflows/"+d.ID, "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	got := decodeAs[contracts.FlowDetail](t, rec.Body.Bytes())
	assert.Equal(t, 1, got.PublishedVersion)
	assert.False(t, got.HasDraft)
	assert.JSONEq(t, `{"implement":{"x":0,"y":0}}`, string(got.Versions[0].Layout))

	assert.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/v1/workflows/"+d.ID+"/versions/1/duplicate", "", nil).Code)
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/v1/workflows/"+d.ID+"/versions/1/duplicate", "", nil).Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, http.MethodDelete, "/api/v1/workflows/"+d.ID+"/draft", "", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodDelete, "/api/v1/workflows/"+d.ID+"/draft", "", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, "/api/v1/workflows/not-a-uuid", "", nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodPost, "/api/v1/workflows/"+d.ID+"/versions/x/duplicate", "", nil).Code)

	rec = do(t, h, http.MethodPatch, "/api/v1/workflows/"+d.ID, `{"name":"Renombrado"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Resolution through a notebook and an idea.
	rec = do(t, h, http.MethodPost, "/api/v1/spaces", `{"type":"project","name":"P"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	sp := decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes())
	rec = do(t, h, http.MethodGet, "/api/v1/spaces/"+sp.ID+"/flow", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, contracts.FlowSourceGlobal, decodeAs[contracts.ResolvedFlow](t, rec.Body.Bytes()).Source)
	rec = do(t, h, http.MethodPut, "/api/v1/spaces/"+sp.ID+"/flow", `{"flow_id":"`+d.ID+`"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	r := decodeAs[contracts.ResolvedFlow](t, rec.Body.Bytes())
	assert.Equal(t, contracts.FlowSourceSpace, r.Source)
	assert.Equal(t, d.ID, r.FlowID)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPut, "/api/v1/spaces/"+sp.ID+"/flow", `{"flow_id":"01900000-0000-7000-8000-00000000beef"}`, nil).Code)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodPut, "/api/v1/stories/01900000-0000-7000-8000-00000000beef/flow", `{"flow_id":null}`, nil).Code)
	assert.Equal(t, http.StatusNoContent, do(t, h, http.MethodPost, "/api/v1/workflows/"+d.ID+"/make-default", "", nil).Code)

	rec = do(t, h, http.MethodGet, "/api/v1/workflows?space_id="+sp.ID, "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, decodeAs[[]contracts.FlowView](t, rec.Body.Bytes()), 2)
}

func TestPromptsAPI(t *testing.T) {
	h := flowsHandler(t)
	rec := do(t, h, http.MethodGet, "/api/v1/skills", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, decodeAs[[]contracts.PromptTemplateView](t, rec.Body.Bytes()), 6, "the seeded prompts, with the ones of the conflict resolver, the elaboration and the Task reporter")

	body, _ := json.Marshal(contracts.CreatePromptRequest{Key: "style", Name: "Estilo", Role: "style", Content: "Style of {{unit.spec}} {{nope}}"})
	rec = do(t, h, http.MethodPost, "/api/v1/skills", string(body), nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusConflict, do(t, h, http.MethodPost, "/api/v1/skills", string(body), nil).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPost, "/api/v1/skills/style/publish", "", nil).Code, "unknown variable")

	rec = do(t, h, http.MethodPut, "/api/v1/skills/style/draft", `{"content":"Style of {{unit.spec}}"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = do(t, h, http.MethodPost, "/api/v1/skills/style/versions/1/render", `{"variables":{"unit.spec":"X"}}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "Style of X", decodeAs[contracts.RenderPromptResponse](t, rec.Body.Bytes()).Text, "drafts preview")
	require.Equal(t, http.StatusOK, do(t, h, http.MethodPost, "/api/v1/skills/style/publish", "", nil).Code)

	rec = do(t, h, http.MethodGet, "/api/v1/skills/style", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	p := decodeAs[contracts.PromptDetail](t, rec.Body.Bytes())
	assert.Equal(t, 1, p.PublishedVersion)
	assert.Equal(t, []string{"unit.spec"}, p.Versions[0].Variables)
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, "/api/v1/skills/ghost", "", nil).Code)
	assert.Equal(t, http.StatusCreated, do(t, h, http.MethodPost, "/api/v1/skills/style/versions/1/duplicate", "", nil).Code)
}

func TestOldAPIRoutesAreGone(t *testing.T) {
	h := server.NewHandler(server.Deps{})
	for _, path := range []string{"/api/v1/ideas", "/api/v1/ideas/I-1", "/api/v1/flows", "/api/v1/prompts", "/api/v1/prompt-blobs/abc", "/api/v1/tasks/T-1", "/api/v1/meta/prompt-variables"} {
		assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, path, "", nil).Code, path)
	}
}
