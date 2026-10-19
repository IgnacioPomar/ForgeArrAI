package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"dor/internal/flows"
	"dor/pkg/contracts"
)

// FlowService serves flows and prompts. Implementations return the errors of
// package flows: ErrNotFound, ErrInvalid (*InvalidFlowError for definitions
// that do not validate), ErrConflict and ErrForbidden.
type FlowService interface {
	ListFlows(ctx context.Context, spaceID string) ([]contracts.FlowView, error)
	GetFlow(ctx context.Context, id string) (contracts.FlowDetail, error)
	CreateFlow(ctx context.Context, req contracts.CreateFlowRequest) (contracts.FlowDetail, error)
	RenameFlow(ctx context.Context, id string, req contracts.UpdateFlowRequest) (contracts.FlowDetail, error)
	SaveFlowDraft(ctx context.Context, id string, req contracts.SaveFlowDraftRequest) (contracts.FlowVersionView, error)
	DiscardFlowDraft(ctx context.Context, id string) error
	DuplicateFlowVersion(ctx context.Context, id string, version int) (contracts.FlowVersionView, error)
	PublishFlow(ctx context.Context, id string) (contracts.FlowVersionView, error)
	ValidateDefinition(ctx context.Context, raw json.RawMessage) (contracts.ValidateFlowResponse, error)
	SetGlobalDefault(ctx context.Context, flowID string) error
	SetSpaceFlow(ctx context.Context, spaceID string, flowID *string) error
	SetIdeaFlow(ctx context.Context, ideaID string, flowID *string) error
	ResolveSpace(ctx context.Context, spaceID string) (contracts.ResolvedFlow, error)
	ResolveIdea(ctx context.Context, ideaID string) (contracts.ResolvedFlow, error)
	ResolveSpaceElaborationPrompt(ctx context.Context, spaceID string) (contracts.SpaceElaborationPromptView, error)
	SetSpaceElaborationPrompt(ctx context.Context, spaceID string, key *string) error

	ListPrompts(ctx context.Context) ([]contracts.PromptTemplateView, error)
	GetPrompt(ctx context.Context, key string) (contracts.PromptDetail, error)
	CreatePrompt(ctx context.Context, req contracts.CreatePromptRequest) (contracts.PromptDetail, error)
	SavePromptDraft(ctx context.Context, key string, req contracts.SavePromptDraftRequest) (contracts.PromptVersionView, error)
	DuplicatePromptVersion(ctx context.Context, key string, version int) (contracts.PromptVersionView, error)
	PublishPrompt(ctx context.Context, key string) (contracts.PromptVersionView, error)
	PreviewPrompt(ctx context.Context, key string, version int, req contracts.RenderPromptRequest) (contracts.RenderPromptResponse, error)
}

const CodeForbidden = "forbidden"

func (a *api) flowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/meta/prompt-variables", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, flows.Variables)
	})
	mux.HandleFunc("GET /api/v1/flows", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.deps.Flows.ListFlows(r.Context(), r.URL.Query().Get("space_id"))
		return reply(w, http.StatusOK, list, err)
	}))
	mux.HandleFunc("POST /api/v1/flows", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CreateFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Flows.CreateFlow(r.Context(), req)
		return reply(w, http.StatusCreated, d, err)
	}))
	// Live validation of the editor: problems come back as issues, located
	// by step, with 200.
	mux.HandleFunc("POST /api/v1/flows/validate", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.ValidateFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Flows.ValidateDefinition(r.Context(), req.Definition)
		return reply(w, http.StatusOK, resp, err)
	}))
	mux.HandleFunc("GET /api/v1/flows/{id}", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		d, err := a.deps.Flows.GetFlow(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, d, err)
	}))
	mux.HandleFunc("PATCH /api/v1/flows/{id}", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.UpdateFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Flows.RenameFlow(r.Context(), r.PathValue("id"), req)
		return reply(w, http.StatusOK, d, err)
	}))
	mux.HandleFunc("PUT /api/v1/flows/{id}/draft", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SaveFlowDraftRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Flows.SaveFlowDraft(r.Context(), r.PathValue("id"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("DELETE /api/v1/flows/{id}/draft", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		return noContent(w, a.deps.Flows.DiscardFlowDraft(r.Context(), r.PathValue("id")))
	}))
	mux.HandleFunc("POST /api/v1/flows/{id}/publish", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Flows.PublishFlow(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/flows/{id}/versions/{version}/duplicate", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil {
			return flows.ErrNotFound
		}
		v, err := a.deps.Flows.DuplicateFlowVersion(r.Context(), r.PathValue("id"), n)
		return reply(w, http.StatusCreated, v, err)
	}))
	mux.HandleFunc("POST /api/v1/flows/{id}/make-default", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		return noContent(w, a.deps.Flows.SetGlobalDefault(r.Context(), r.PathValue("id")))
	}))

	mux.HandleFunc("GET /api/v1/spaces/{id}/flow", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		f, err := a.deps.Flows.ResolveSpace(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, f, err)
	}))
	mux.HandleFunc("PUT /api/v1/spaces/{id}/flow", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SetFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		if err := a.deps.Flows.SetSpaceFlow(r.Context(), r.PathValue("id"), req.FlowID); err != nil {
			return err
		}
		f, err := a.deps.Flows.ResolveSpace(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, f, err)
	}))
	mux.HandleFunc("GET /api/v1/spaces/{id}/elaboration-prompt", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Flows.ResolveSpaceElaborationPrompt(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("PUT /api/v1/spaces/{id}/elaboration-prompt", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		// "key" must be present: {} is not a request to clear it (null is).
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			return badRequest(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return badRequest(err)
		}
		if _, ok := fields["key"]; !ok {
			return badRequest(errors.New("key is required (null inherits)"))
		}
		var req contracts.SetSpaceElaborationPromptRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return badRequest(err)
		}
		if err := a.deps.Flows.SetSpaceElaborationPrompt(r.Context(), r.PathValue("id"), req.Key); err != nil {
			return err
		}
		v, err := a.deps.Flows.ResolveSpaceElaborationPrompt(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("GET /api/v1/ideas/{id}/flow", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		f, err := a.deps.Flows.ResolveIdea(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, f, err)
	}))
	mux.HandleFunc("PUT /api/v1/ideas/{id}/flow", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SetFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		if err := a.deps.Flows.SetIdeaFlow(r.Context(), r.PathValue("id"), req.FlowID); err != nil {
			return err
		}
		f, err := a.deps.Flows.ResolveIdea(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, f, err)
	}))

	mux.HandleFunc("GET /api/v1/prompts", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.deps.Flows.ListPrompts(r.Context())
		return reply(w, http.StatusOK, list, err)
	}))
	mux.HandleFunc("POST /api/v1/prompts", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CreatePromptRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Flows.CreatePrompt(r.Context(), req)
		return reply(w, http.StatusCreated, d, err)
	}))
	mux.HandleFunc("GET /api/v1/prompts/{key}", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		d, err := a.deps.Flows.GetPrompt(r.Context(), r.PathValue("key"))
		return reply(w, http.StatusOK, d, err)
	}))
	mux.HandleFunc("PUT /api/v1/prompts/{key}/draft", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SavePromptDraftRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Flows.SavePromptDraft(r.Context(), r.PathValue("key"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/prompts/{key}/publish", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Flows.PublishPrompt(r.Context(), r.PathValue("key"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/prompts/{key}/versions/{version}/duplicate", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil {
			return flows.ErrNotFound
		}
		v, err := a.deps.Flows.DuplicatePromptVersion(r.Context(), r.PathValue("key"), n)
		return reply(w, http.StatusCreated, v, err)
	}))
	mux.HandleFunc("POST /api/v1/prompts/{key}/versions/{version}/render", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil {
			return flows.ErrNotFound
		}
		var req contracts.RenderPromptRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Flows.PreviewPrompt(r.Context(), r.PathValue("key"), n, req)
		return reply(w, http.StatusOK, resp, err)
	}))
}

// reply writes v when err is nil and returns err otherwise.
func reply(w http.ResponseWriter, status int, v any, err error) error {
	if err == nil {
		writeJSON(w, status, v)
	}
	return err
}

func noContent(w http.ResponseWriter, err error) error {
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

// flows adapts a handler that returns an error to the API error format.
func (a *api) flows(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.deps.Flows == nil {
			a.fail(w, http.StatusNotImplemented, "not_implemented")
			return
		}
		if err := h(w, r); err != nil {
			a.flowError(w, err)
		}
	}
}

func (a *api) flowError(w http.ResponseWriter, err error) {
	var bad badRequestError
	var invalid *flows.InvalidFlowError
	switch {
	case errors.As(err, &bad):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, bad.Error(), requestID(a.deps))
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusUnprocessableEntity, contracts.FlowValidationError{
			Code: CodeInvalidFlow, Message: invalid.Error(), RequestID: requestID(a.deps), Issues: invalid.Issues,
		})
	case errors.Is(err, flows.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, flows.ErrForbidden):
		writeErrorMessage(w, http.StatusForbidden, CodeForbidden, err.Error(), requestID(a.deps))
	case errors.Is(err, flows.ErrInvalid):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
	case errors.Is(err, flows.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
	default:
		a.log.Error("flow operation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	}
}

// CodeInvalidFlow is the code of the 422 for a definition that does not validate.
const CodeInvalidFlow = "invalid_flow"
