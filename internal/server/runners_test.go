package server_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/registry"
	"dor/internal/server"
	"dor/internal/space"
	"dor/internal/store/storetest"
	"dor/internal/uuid"
	"dor/pkg/contracts"
)

func TestRegistryWithoutDatabase(t *testing.T) {
	h := server.NewHandler(server.Deps{NewRequestID: func() string { return "req-1" }})
	assertError(t, do(t, h, http.MethodPost, "/runner/v1/runners/register", "{}", nil), http.StatusNotImplemented, "not_implemented")
}

func TestRegistryAPI(t *testing.T) {
	pool := storetest.New(t)
	spaces := space.New(pool, time.Now, nil)
	h := server.NewHandler(server.Deps{
		Spaces:       spaces,
		Registry:     registry.New(pool, registry.Config{}, time.Now, nil),
		NewRequestID: func() string { return "req-1" },
		RunnerToken:  "rt",
		APIToken:     "at",
	})
	runnerAuth := map[string]string{"Authorization": "Bearer rt"}
	apiAuth := map[string]string{"Authorization": "Bearer at"}

	empty, err := spaces.Create(t.Context(), contracts.CreateSpaceRequest{Type: "project", Name: "Empty"})
	require.NoError(t, err)
	full, err := spaces.Create(t.Context(), contracts.CreateSpaceRequest{Type: "project", Name: "Full"})
	require.NoError(t, err)
	_, err = spaces.AddRepository(t.Context(), full.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://github.com/org/full"})
	require.NoError(t, err)

	runnerID, instanceID, dev := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	body := fmt.Sprintf(`{"runner_id":%q,"instance":{"id":%q,"role":"planner"},"devcontainer_id":%q,
		"working_copy":{"id":"wc1","root_path":"/workspaces/foo","cwd":"/workspaces/foo/sub"},
		"repo":{"key":"github.com/org/foo","remotes":[{"name":"origin","url":"https://x:tok@github.com/org/foo.git"}],"branch":"main","commit":"abc123","project_name":"foo"},
		"host":{"hostname":"h","os":"linux","runner_version":"1"}}`, runnerID, instanceID, dev)

	assertError(t, do(t, h, http.MethodPost, "/runner/v1/runners/register", body, apiAuth), http.StatusUnauthorized, server.CodeUnauthorized)
	rec := do(t, h, http.MethodPost, "/runner/v1/runners/register", body, runnerAuth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	reg := decodeAs[contracts.RegisterRunnerResponse](t, rec.Body.Bytes())
	assert.Equal(t, contracts.RegistrationUnassigned, reg.Status)
	assert.Nil(t, reg.Project)
	assert.Contains(t, reg.AbsorbableProjects, contracts.ProjectRef{ID: empty.ID, Name: "Empty"})
	assert.Equal(t, 30, reg.HeartbeatIntervalS)

	rec = do(t, h, http.MethodGet, "/api/v1/runners?unassigned=true", "", apiAuth)
	require.Equal(t, http.StatusOK, rec.Code)
	list := decodeAs[contracts.RunnerList](t, rec.Body.Bytes())
	require.Len(t, list.Runners, 1)
	assert.NotContains(t, rec.Body.String(), "tok@", "credentials must not be stored")

	absorb := fmt.Sprintf(`{"runner_id":%q}`, runnerID)
	assertError(t, do(t, h, http.MethodPost, "/api/v1/spaces/"+full.ID+"/absorb-runner", absorb, apiAuth), http.StatusConflict, server.CodeConflict)
	assertError(t, do(t, h, http.MethodPost, "/api/v1/spaces/"+uuid.NewV7()+"/absorb-runner", absorb, apiAuth), http.StatusNotFound, server.CodeNotFound)
	rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+empty.ID+"/absorb-runner", absorb, apiAuth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	abs := decodeAs[contracts.AbsorbRunnerResponse](t, rec.Body.Bytes())
	require.NotNil(t, abs.SourceRepository)
	assert.Equal(t, "https://github.com/org/foo.git", abs.SourceRepository.URL)

	rec = do(t, h, http.MethodPost, "/runner/v1/runners/"+runnerID+"/heartbeat", `{"status":"busy","task":"T-1"}`, runnerAuth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	hb := decodeAs[contracts.RunnerPresenceResponse](t, rec.Body.Bytes())
	assert.Equal(t, contracts.RegistrationMatched, hb.Status)
	assert.Equal(t, empty.ID, hb.Project.ID)

	rec = do(t, h, http.MethodGet, "/api/v1/spaces/"+empty.ID+"/runners", "", apiAuth)
	require.Equal(t, http.StatusOK, rec.Code)
	tree := decodeAs[contracts.ProjectRunners](t, rec.Body.Bytes())
	require.Len(t, tree.Devcontainers, 1)
	assert.Equal(t, dev, tree.Devcontainers[0].ID)
	inst := tree.Devcontainers[0].WorkingCopies[0].Instances[0]
	assert.Equal(t, instanceID, inst.ID)
	assert.Equal(t, "planner", inst.Role)
	assert.Equal(t, "busy", inst.Runner.Status)

	// Same instance id from another working copy while the first is alive.
	conflict := fmt.Sprintf(`{"runner_id":%q,"instance":{"id":%q},"devcontainer_id":%q,"working_copy":{"id":"wc2","root_path":"/x","cwd":"/x"},"repo":null,"host":{"hostname":"h","os":"linux","runner_version":"1"}}`,
		uuid.NewV7(), instanceID, uuid.NewV7())
	assertError(t, do(t, h, http.MethodPost, "/runner/v1/runners/register", conflict, runnerAuth), http.StatusConflict, server.CodeInstanceConflict)

	rec = do(t, h, http.MethodPost, "/runner/v1/runners/"+runnerID+"/deregister", "", runnerAuth)
	require.Equal(t, http.StatusNoContent, rec.Code)
	assertError(t, do(t, h, http.MethodPost, "/runner/v1/runners/"+runnerID+"/heartbeat", "", runnerAuth), http.StatusNotFound, server.CodeNotFound)
	assertError(t, do(t, h, http.MethodPost, "/runner/v1/runners/register", `{"runner_id":"x"}`, runnerAuth), http.StatusBadRequest, server.CodeInvalidRequest)
}
