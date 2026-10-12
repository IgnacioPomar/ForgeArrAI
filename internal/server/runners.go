package server

import (
	"context"
	"errors"
	"net/http"

	"dor/internal/registry"
	"dor/pkg/contracts"
)

// RegistryService keeps the runner registry. Implementations return
// registry.ErrNotFound, ErrInvalid, ErrConflict and ErrInstanceConflict.
type RegistryService interface {
	Register(ctx context.Context, req contracts.RegisterRunnerRequest) (contracts.RegisterRunnerResponse, error)
	Heartbeat(ctx context.Context, runnerID string, req contracts.RunnerPresenceRequest) (contracts.RunnerPresenceResponse, error)
	Deregister(ctx context.Context, runnerID string) error
	Absorb(ctx context.Context, spaceID string, req contracts.AbsorbRunnerRequest) (contracts.AbsorbRunnerResponse, error)
	ProjectRunners(ctx context.Context, spaceID string) (contracts.ProjectRunners, error)
	Runners(ctx context.Context, unassigned bool) (contracts.RunnerList, error)
}

// CodeInstanceConflict: the instance id is alive in another working copy;
// the runner must take a new instance and register again.
const CodeInstanceConflict = "instance_conflict"

// registryRoutes: the runner side lives under /runner/v1 (runner token),
// absorption and listings under /api/v1 (API token). GET /api/v1/runners?
// unassigned=true (in planningRoutes, which owns the path) and
// GET /api/v1/runner-processes list the online runners of the registry.
func (a *api) registryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /runner/v1/runners/register", a.registry(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.RegisterRunnerRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Registry.Register(r.Context(), req)
		if err == nil {
			writeJSON(w, http.StatusOK, resp)
		}
		return err
	}))
	mux.HandleFunc("POST /runner/v1/runners/{id}/heartbeat", a.registry(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.RunnerPresenceRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Registry.Heartbeat(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusOK, resp)
		}
		return err
	}))
	mux.HandleFunc("POST /runner/v1/runners/{id}/deregister", a.registry(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Registry.Deregister(r.Context(), r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("POST /api/v1/spaces/{id}/absorb-runner", a.registry(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.AbsorbRunnerRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Registry.Absorb(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusOK, resp)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/spaces/{id}/runners", a.registry(func(w http.ResponseWriter, r *http.Request) error {
		resp, err := a.deps.Registry.ProjectRunners(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, resp)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/runner-processes", a.registry(func(w http.ResponseWriter, r *http.Request) error {
		resp, err := a.deps.Registry.Runners(r.Context(), r.URL.Query().Get("unassigned") == "true")
		if err == nil {
			writeJSON(w, http.StatusOK, resp)
		}
		return err
	}))
}

// registry adapts a handler that returns an error to the API error format.
func (a *api) registry(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.deps.Registry == nil {
			a.fail(w, http.StatusNotImplemented, "not_implemented")
			return
		}
		if err := h(w, r); err != nil {
			a.registryError(w, err)
		}
	}
}

func (a *api) registryError(w http.ResponseWriter, err error) {
	var bad badRequestError
	switch {
	case errors.As(err, &bad):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, bad.Error(), requestID(a.deps))
	case errors.Is(err, registry.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, registry.ErrInvalid):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
	case errors.Is(err, registry.ErrInstanceConflict):
		writeErrorMessage(w, http.StatusConflict, CodeInstanceConflict, err.Error(), requestID(a.deps))
	case errors.Is(err, registry.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
	default:
		a.log.Error("registry operation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	}
}

// unassignedRunners serves GET /api/v1/runners?unassigned=…, the path shared
// with the runners seen by the planning queue.
func (a *api) unassignedRunners(w http.ResponseWriter, r *http.Request) {
	a.registry(func(w http.ResponseWriter, r *http.Request) error {
		resp, err := a.deps.Registry.Runners(r.Context(), r.URL.Query().Get("unassigned") == "true")
		if err == nil {
			writeJSON(w, http.StatusOK, resp)
		}
		return err
	})(w, r)
}
