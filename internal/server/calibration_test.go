package server_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/server"
	"dor/pkg/contracts"
)

type fakeCalibration struct{}

func (fakeCalibration) Calibration(_ context.Context, f contracts.CalibrationFilter) (contracts.CalibrationReport, error) {
	return contracts.CalibrationReport{Executions: 2, Tasks: len(f.StoryID)}, nil
}

func TestCalibrationAPI(t *testing.T) {
	assert.Equal(t, http.StatusNotImplemented, do(t, server.NewHandler(server.Deps{}), http.MethodGet, "/api/v1/calibration", "", nil).Code)
	h := server.NewHandler(server.Deps{Calibration: fakeCalibration{}, NewRequestID: func() string { return "r" }})
	rec := do(t, h, http.MethodGet, "/api/v1/calibration", "", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"tasks":2`)
}

func TestCalibrationAPIFilter(t *testing.T) {
	h := server.NewHandler(server.Deps{Calibration: fakeCalibration{}, NewRequestID: func() string { return "r" }})
	rec := do(t, h, http.MethodGet, "/api/v1/calibration?idea=abc&since=2026-01-01T00:00:00Z", "", nil)
	assert.Contains(t, rec.Body.String(), `"units":3`)
	assert.Equal(t, http.StatusBadRequest, do(t, h, http.MethodGet, "/api/v1/calibration?since=x", "", nil).Code)
}
