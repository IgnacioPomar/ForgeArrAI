package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"dor/pkg/contracts"
)

var errBadSince = errors.New("since must be an RFC 3339 time")

// CalibrationService serves the consumption of the units against their
// selection.
type CalibrationService interface {
	Calibration(ctx context.Context, f contracts.CalibrationFilter) (contracts.CalibrationReport, error)
}

func (a *api) calibrationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/calibration", func(w http.ResponseWriter, r *http.Request) {
		if a.deps.Calibration == nil {
			a.fail(w, http.StatusNotImplemented, "not_implemented")
			return
		}
		f := contracts.CalibrationFilter{StoryID: r.URL.Query().Get("idea")}
		if v := r.URL.Query().Get("since"); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				a.planningError(w, badRequest(errBadSince))
				return
			}
			f.Since = t
		}
		resp, err := a.deps.Calibration.Calibration(r.Context(), f)
		if err := reply(w, http.StatusOK, resp, err); err != nil {
			a.planningError(w, err)
		}
	})
}
