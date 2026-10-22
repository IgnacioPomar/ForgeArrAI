package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"dor/pkg/contracts"
)

// SelectionService serves the review of the unit selections of a plan:
// reading them, correcting scores and deciding exceptions. Implementations
// return the errors of package planning (ErrNotFound, ErrInvalid,
// ErrConflict).
type SelectionService interface {
	LatestTaskSelections(ctx context.Context, storyID string) (contracts.TaskSelectionsResponse, error)
	PlanTaskSelections(ctx context.Context, storyID string, version int) (contracts.TaskSelectionsResponse, error)
	EditTaskScores(ctx context.Context, storyID string, version int, taskID string, req contracts.EditTaskScoresRequest) (contracts.TaskSelectionView, error)
	DecideTaskException(ctx context.Context, storyID string, version int, taskID string, req contracts.DecideTaskExceptionRequest) (contracts.TaskSelectionView, error)
}

var errBadVersion = errors.New("version must be a positive integer")

func (a *api) selectionRoutes(mux *http.ServeMux) {
	handle := func(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if a.deps.Selection == nil {
				a.fail(w, http.StatusNotImplemented, "not_implemented")
				return
			}
			if err := h(w, r); err != nil {
				a.planningError(w, err)
			}
		}
	}
	mux.HandleFunc("GET /api/v1/stories/{id}/units/selection", handle(func(w http.ResponseWriter, r *http.Request) error {
		if v := r.URL.Query().Get("version"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return badRequest(errBadVersion)
			}
			resp, err := a.deps.Selection.PlanTaskSelections(r.Context(), r.PathValue("id"), n)
			return reply(w, http.StatusOK, resp, err)
		}
		resp, err := a.deps.Selection.LatestTaskSelections(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, resp, err)
	}))
	mux.HandleFunc("PATCH /api/v1/stories/{id}/plans/{version}/units/{unit}/scores", handle(func(w http.ResponseWriter, r *http.Request) error {
		version, err := strconv.Atoi(r.PathValue("version"))
		if err != nil || version < 1 {
			return badRequest(errBadVersion)
		}
		var req contracts.EditTaskScoresRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		req.Author = a.policyAuthor(req.Author)
		v, err := a.deps.Selection.EditTaskScores(r.Context(), r.PathValue("id"), version, r.PathValue("unit"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/stories/{id}/plans/{version}/units/{unit}/exception", handle(func(w http.ResponseWriter, r *http.Request) error {
		version, err := strconv.Atoi(r.PathValue("version"))
		if err != nil || version < 1 {
			return badRequest(errBadVersion)
		}
		var req contracts.DecideTaskExceptionRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		req.Author = a.policyAuthor(req.Author)
		v, err := a.deps.Selection.DecideTaskException(r.Context(), r.PathValue("id"), version, r.PathValue("unit"), req)
		return reply(w, http.StatusOK, v, err)
	}))
}
