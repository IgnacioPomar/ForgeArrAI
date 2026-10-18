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
	edit    contracts.EditUnitScoresRequest
	decide  contracts.DecideUnitExceptionRequest
	err     error
}

func (f *fakeSelection) LatestUnitSelections(_ context.Context, id string) (contracts.UnitSelectionsResponse, error) {
	return contracts.UnitSelectionsResponse{PlanVersion: 2, Units: []contracts.UnitSelectionView{{UnitID: id}}}, f.err
}

func (f *fakeSelection) PlanUnitSelections(_ context.Context, _ string, v int) (contracts.UnitSelectionsResponse, error) {
	f.version = v
	return contracts.UnitSelectionsResponse{PlanVersion: v}, f.err
}

func (f *fakeSelection) EditUnitScores(_ context.Context, _ string, v int, unit string, req contracts.EditUnitScoresRequest) (contracts.UnitSelectionView, error) {
	f.version, f.edit = v, req
	return contracts.UnitSelectionView{UnitID: unit}, f.err
}

func (f *fakeSelection) DecideUnitException(_ context.Context, _ string, v int, unit string, req contracts.DecideUnitExceptionRequest) (contracts.UnitSelectionView, error) {
	f.version, f.decide = v, req
	return contracts.UnitSelectionView{UnitID: unit}, f.err
}

func TestSelectionAPI(t *testing.T) {
	f := &fakeSelection{}
	h := server.NewHandler(server.Deps{Selection: f, APIToken: "tok", NewRequestID: func() string { return "r" }})
	auth := map[string]string{"Authorization": "Bearer tok"}
	const idea = "/api/v1/ideas/i1"

	assert.Equal(t, http.StatusUnauthorized, do(t, h, http.MethodGet, idea+"/units/selection", "", nil).Code)
	rec := do(t, h, http.MethodGet, idea+"/units/selection", "", auth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 2, decodeAs[contracts.UnitSelectionsResponse](t, rec.Body.Bytes()).PlanVersion)
	require.Equal(t, http.StatusOK, do(t, h, http.MethodGet, idea+"/units/selection?version=3", "", auth).Code)
	assert.Equal(t, 3, f.version)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodGet, idea+"/units/selection?version=x", "", auth).Code)

	// The declared author is only a label when the API token is on.
	rec = do(t, h, http.MethodPatch, idea+"/plans/2/units/u1/scores", `{"scores":[{"factor":"coupling","points":2}],"reason":"r","author":"ana"}`, auth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 2, f.version)
	assert.Equal(t, "r", f.edit.Reason)
	assert.Equal(t, "api-token (declared: ana)", f.edit.Author)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPatch, idea+"/plans/2/units/u1/scores", `{"bogus":1}`, auth).Code)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodPatch, idea+"/plans/zero/units/u1/scores", `{}`, auth).Code)

	rec = do(t, h, http.MethodPost, idea+"/plans/2/units/u1/exception", `{"approved":true,"reason":"ok"}`, auth)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, f.decide.Approved)
	assert.Equal(t, "api-token", f.decide.Author)

	for err, status := range map[error]int{planning.ErrNotFound: 404, planning.ErrConflict: 409, planning.ErrInvalid: 400} {
		f.err = err
		assert.Equal(t, status, do(t, h, http.MethodPost, idea+"/plans/2/units/u1/exception", `{"approved":true}`, auth).Code)
	}
}

func TestSelectionAPINotConfigured(t *testing.T) {
	h := server.NewHandler(server.Deps{})
	assert.Equal(t, http.StatusNotImplemented, do(t, h, http.MethodGet, "/api/v1/ideas/i1/units/selection", "", nil).Code)
}
