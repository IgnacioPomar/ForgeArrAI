package server_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/server"
	"dor/pkg/contracts"
)

type fakeSelection struct {
	version int
	edit    contracts.EditTaskScoresRequest
	decide  contracts.DecideTaskExceptionRequest
	err     error
}

func (f *fakeSelection) LatestTaskSelections(_ context.Context, id string) (contracts.TaskSelectionsResponse, error) {
	return contracts.TaskSelectionsResponse{PlanVersion: 2, Tasks: []contracts.TaskSelectionView{{TaskID: id}}}, f.err
}

func (f *fakeSelection) PlanTaskSelections(_ context.Context, _ string, v int) (contracts.TaskSelectionsResponse, error) {
	f.version = v
	return contracts.TaskSelectionsResponse{PlanVersion: v}, f.err
}

func (f *fakeSelection) EditTaskScores(_ context.Context, _ string, v int, task string, req contracts.EditTaskScoresRequest) (contracts.TaskSelectionView, error) {
	f.version, f.edit = v, req
	return contracts.TaskSelectionView{TaskID: task}, f.err
}

func (f *fakeSelection) DecideTaskException(_ context.Context, _ string, v int, task string, req contracts.DecideTaskExceptionRequest) (contracts.TaskSelectionView, error) {
	f.version, f.decide = v, req
	return contracts.TaskSelectionView{TaskID: task}, f.err
}

func TestSelectionAPI(t *testing.T) {
	f := &fakeSelection{}
	h := server.NewHandler(server.Deps{Selection: f, APIToken: "tok", NewRequestID: func() string { return "r" }})
	auth := map[string]string{"Authorization": "Bearer tok"}
	const story = "/api/v1/stories/i1"

	assert.Equal(t, http.StatusUnauthorized, do(t, h, http.MethodGet, story+"/units/selection", "", nil).Code)
	rec := do(t, h, http.MethodGet, story+"/units/selection", "", auth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 2, decodeAs[contracts.TaskSelectionsResponse](t, rec.Body.Bytes()).PlanVersion)
	require.Equal(t, http.StatusOK, do(t, h, http.MethodGet, story+"/units/selection?version=3", "", auth).Code)
	assert.Equal(t, 3, f.version)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodGet, story+"/units/selection?version=x", "", auth).Code)

	// The declared author is only a label when the API token is on.
	rec = do(t, h, http.MethodPatch, story+"/plans/2/units/u1/scores", `{"scores":[{"factor":"coupling","points":2}],"reason":"r","author":"ana"}`, auth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 2, f.version)
	assert.Equal(t, "r", f.edit.Reason)
	assert.Equal(t, "api-token (declared: ana)", f.edit.Author)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPatch, story+"/plans/2/units/u1/scores", `{"bogus":1}`, auth).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPatch, story+"/plans/zero/units/u1/scores", `{}`, auth).Code)

	rec = do(t, h, http.MethodPost, story+"/plans/2/units/u1/exception", `{"approved":true,"reason":"ok"}`, auth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, f.decide.Approved)
	assert.Equal(t, "api-token", f.decide.Author)

	for err, status := range map[error]int{planning.ErrNotFound: 404, planning.ErrConflict: 409, planning.ErrInvalid: 400} {
		f.err = err
		assert.Equal(t, status, do(t, h, http.MethodPost, story+"/plans/2/units/u1/exception", `{"approved":true}`, auth).Code)
	}
}

func TestSelectionAPINotConfigured(t *testing.T) {
	h := server.NewHandler(server.Deps{})
	assert.Equal(t, http.StatusNotImplemented, do(t, h, http.MethodGet, "/api/v1/stories/i1/units/selection", "", nil).Code)
}
