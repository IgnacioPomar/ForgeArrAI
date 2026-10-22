package server

import (
	"net/http"

	"dor/pkg/contracts"
)

func traceFilter(r *http.Request) contracts.TraceFilter {
	q := r.URL.Query()
	return contracts.TraceFilter{ExecutionID: q.Get("task_id"), Phase: q.Get("phase"), Role: q.Get("role"), Pending: q.Get("pending") == "true"}
}

// registerTrace serves the trace of the calls and commands: read-only.
func (a *api) registerTrace(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/stories/{id}/trace", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		view, err := a.deps.Planning.StoryTrace(r.Context(), r.PathValue("id"), traceFilter(r))
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/executions/{id}/trace", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		view, err := a.deps.Planning.ExecutionTrace(r.Context(), r.PathValue("id"), traceFilter(r))
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/skill-blobs/{sha}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		view, err := a.deps.Planning.PromptBlob(r.Context(), r.PathValue("sha"))
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
}
