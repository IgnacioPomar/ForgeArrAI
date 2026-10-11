package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"dor/internal/space"
	"dor/pkg/contracts"
)

// SpaceService serves the work notebooks, their repositories and tags.
// Implementations return space.ErrNotFound, space.ErrInvalid and
// space.ErrConflict.
type SpaceService interface {
	List(ctx context.Context, f space.Filter) ([]contracts.SpaceView, error)
	Create(ctx context.Context, req contracts.CreateSpaceRequest) (contracts.SpaceDetail, error)
	Get(ctx context.Context, id string) (contracts.SpaceDetail, error)
	Update(ctx context.Context, id string, req contracts.UpdateSpaceRequest) (contracts.SpaceDetail, error)
	Delete(ctx context.Context, id string) error
	Move(ctx context.Context, id string, parentID *string) (contracts.SpaceDetail, error)
	Archive(ctx context.Context, id string, cascade bool) (contracts.SpaceDetail, error)
	Unarchive(ctx context.Context, id string) (contracts.SpaceDetail, error)
	Ancestors(ctx context.Context, id string) ([]contracts.SpaceRef, error)
	DescendantIDs(ctx context.Context, id string) ([]string, error)

	Repositories(ctx context.Context, spaceID string) ([]contracts.SpaceRepositoryView, error)
	AddRepository(ctx context.Context, spaceID string, req contracts.AddRepositoryRequest) (contracts.SpaceRepositoryView, error)
	UpdateRepository(ctx context.Context, spaceID, repoID string, req contracts.UpdateRepositoryRequest) (contracts.SpaceRepositoryView, error)
	RemoveRepository(ctx context.Context, spaceID, repoID string) error
	CopyParentRepositories(ctx context.Context, spaceID string) ([]contracts.SpaceRepositoryView, error)

	Tags(ctx context.Context, prefix string, limit int) ([]contracts.TagView, error)
	CreateTag(ctx context.Context, req contracts.CreateTagRequest) (contracts.TagView, error)
	UpdateTag(ctx context.Context, id string, req contracts.UpdateTagRequest) (contracts.TagView, error)
	DeleteTag(ctx context.Context, id string) error
	AssignTag(ctx context.Context, spaceID, tagID string) error
	UnassignTag(ctx context.Context, spaceID, tagID string) error
}

func (a *api) spaceRoutes(mux *http.ServeMux) {
	// The enum and its suggested nesting do not need the database.
	mux.HandleFunc("GET /api/v1/meta/space-types", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, space.Meta())
	})
	mux.HandleFunc("GET /api/v1/spaces", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		f := space.Filter{
			Type: q.Get("type"), Status: q.Get("status"), Tag: q.Get("tag"),
			Tree: q.Get("tree") == "true", IncludeDescendants: q.Get("include_descendants") == "true",
		}
		if q.Has("parent_id") && q.Get("parent_id") != "" {
			id := q.Get("parent_id")
			f.ParentID = &id
		}
		list, err := a.deps.Spaces.List(r.Context(), f)
		if err == nil {
			writeJSON(w, http.StatusOK, list)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/spaces", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CreateSpaceRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Spaces.Create(r.Context(), req)
		if err == nil {
			writeJSON(w, http.StatusCreated, d)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/spaces/{id}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		d, err := a.deps.Spaces.Get(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, d)
		}
		return err
	}))
	mux.HandleFunc("PATCH /api/v1/spaces/{id}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.UpdateSpaceRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Spaces.Update(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusOK, d)
		}
		return err
	}))
	mux.HandleFunc("DELETE /api/v1/spaces/{id}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Spaces.Delete(r.Context(), r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("POST /api/v1/spaces/{id}/move", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.MoveSpaceRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Spaces.Move(r.Context(), r.PathValue("id"), req.ParentID)
		if err == nil {
			writeJSON(w, http.StatusOK, d)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/spaces/{id}/archive", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.ArchiveSpaceRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Spaces.Archive(r.Context(), r.PathValue("id"), req.Cascade)
		if err == nil {
			writeJSON(w, http.StatusOK, d)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/spaces/{id}/unarchive", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		d, err := a.deps.Spaces.Unarchive(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, d)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/spaces/{id}/ancestors", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		refs, err := a.deps.Spaces.Ancestors(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, refs)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/spaces/{id}/repositories", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		repos, err := a.deps.Spaces.Repositories(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, repos)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/spaces/{id}/repositories", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.AddRepositoryRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		repo, err := a.deps.Spaces.AddRepository(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusCreated, repo)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/spaces/{id}/repositories/copy-from-parent", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		repos, err := a.deps.Spaces.CopyParentRepositories(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, repos)
		}
		return err
	}))
	mux.HandleFunc("PATCH /api/v1/spaces/{id}/repositories/{repoId}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.UpdateRepositoryRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		repo, err := a.deps.Spaces.UpdateRepository(r.Context(), r.PathValue("id"), r.PathValue("repoId"), req)
		if err == nil {
			writeJSON(w, http.StatusOK, repo)
		}
		return err
	}))
	mux.HandleFunc("DELETE /api/v1/spaces/{id}/repositories/{repoId}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Spaces.RemoveRepository(r.Context(), r.PathValue("id"), r.PathValue("repoId")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("PUT /api/v1/spaces/{id}/tags/{tagId}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Spaces.AssignTag(r.Context(), r.PathValue("id"), r.PathValue("tagId")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("DELETE /api/v1/spaces/{id}/tags/{tagId}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Spaces.UnassignTag(r.Context(), r.PathValue("id"), r.PathValue("tagId")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("GET /api/v1/tags", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		tags, err := a.deps.Spaces.Tags(r.Context(), r.URL.Query().Get("q"), limit)
		if err == nil {
			writeJSON(w, http.StatusOK, tags)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/tags", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CreateTagRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		tag, err := a.deps.Spaces.CreateTag(r.Context(), req)
		if err == nil {
			writeJSON(w, http.StatusCreated, tag)
		}
		return err
	}))
	mux.HandleFunc("PATCH /api/v1/tags/{id}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.UpdateTagRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		tag, err := a.deps.Spaces.UpdateTag(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusOK, tag)
		}
		return err
	}))
	mux.HandleFunc("DELETE /api/v1/tags/{id}", a.spaces(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Spaces.DeleteTag(r.Context(), r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
}

// spaces adapts a handler that returns an error to the API error format.
func (a *api) spaces(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.deps.Spaces == nil {
			a.fail(w, http.StatusNotImplemented, "not_implemented")
			return
		}
		if err := h(w, r); err != nil {
			a.spaceError(w, err)
		}
	}
}

func (a *api) spaceError(w http.ResponseWriter, err error) {
	var bad badRequestError
	switch {
	case errors.As(err, &bad):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, bad.Error(), requestID(a.deps))
	case errors.Is(err, space.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, space.ErrInvalid):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
	case errors.Is(err, space.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
	default:
		a.log.Error("space operation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	}
}
