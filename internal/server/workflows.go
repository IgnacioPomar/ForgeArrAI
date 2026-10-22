package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"dor/internal/workflows"
	"dor/pkg/contracts"
)

// FlowService serves flows and prompts. Implementations return the errors of
// package flows: ErrNotFound, ErrInvalid (*InvalidWorkflowError for definitions
// that do not validate), ErrConflict and ErrForbidden.
type FlowService interface {
	ListWorkflows(ctx context.Context, spaceID string) ([]contracts.FlowView, error)
	GetWorkflow(ctx context.Context, id string) (contracts.FlowDetail, error)
	CreateWorkflow(ctx context.Context, req contracts.CreateFlowRequest) (contracts.FlowDetail, error)
	RenameWorkflow(ctx context.Context, id string, req contracts.UpdateFlowRequest) (contracts.FlowDetail, error)
	SaveWorkflowDraft(ctx context.Context, id string, req contracts.SaveFlowDraftRequest) (contracts.FlowVersionView, error)
	DiscardWorkflowDraft(ctx context.Context, id string) error
	DuplicateWorkflowVersion(ctx context.Context, id string, version int) (contracts.FlowVersionView, error)
	PublishWorkflow(ctx context.Context, id string) (contracts.FlowVersionView, error)
	ValidateDefinition(ctx context.Context, raw json.RawMessage) (contracts.ValidateFlowResponse, error)
	SetGlobalDefault(ctx context.Context, flowID string) error
	SetSpaceWorkflow(ctx context.Context, spaceID string, flowID *string) error
	SetStoryWorkflow(ctx context.Context, storyID string, flowID *string) error
	ResolveSpace(ctx context.Context, spaceID string) (contracts.ResolvedFlow, error)
	ResolveStory(ctx context.Context, storyID string) (contracts.ResolvedFlow, error)
	ResolveSpaceElaborationSkill(ctx context.Context, spaceID string) (contracts.SpaceElaborationPromptView, error)
	SetSpaceElaborationSkill(ctx context.Context, spaceID string, key *string) error

	ListSkills(ctx context.Context) ([]contracts.PromptTemplateView, error)
	GetSkill(ctx context.Context, key string) (contracts.PromptDetail, error)
	CreateSkill(ctx context.Context, req contracts.CreatePromptRequest) (contracts.PromptDetail, error)
	SaveSkillDraft(ctx context.Context, key string, req contracts.SavePromptDraftRequest) (contracts.PromptVersionView, error)
	DuplicateSkillVersion(ctx context.Context, key string, version int) (contracts.PromptVersionView, error)
	PublishSkill(ctx context.Context, key string) (contracts.PromptVersionView, error)
	PreviewSkill(ctx context.Context, key string, version int, req contracts.RenderPromptRequest) (contracts.RenderPromptResponse, error)
}

const CodeForbidden = "forbidden"

func (a *api) flowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/meta/skill-variables", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, workflows.Variables)
	})
	mux.HandleFunc("GET /api/v1/workflows", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.deps.Flows.ListWorkflows(r.Context(), r.URL.Query().Get("space_id"))
		return reply(w, http.StatusOK, list, err)
	}))
	mux.HandleFunc("POST /api/v1/workflows", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CreateFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Flows.CreateWorkflow(r.Context(), req)
		return reply(w, http.StatusCreated, d, err)
	}))
	// Live validation of the editor: problems come back as issues, located
	// by step, with 200.
	mux.HandleFunc("POST /api/v1/workflows/validate", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.ValidateFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Flows.ValidateDefinition(r.Context(), req.Definition)
		return reply(w, http.StatusOK, resp, err)
	}))
	mux.HandleFunc("GET /api/v1/workflows/{id}", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		d, err := a.deps.Flows.GetWorkflow(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, d, err)
	}))
	mux.HandleFunc("PATCH /api/v1/workflows/{id}", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.UpdateFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Flows.RenameWorkflow(r.Context(), r.PathValue("id"), req)
		return reply(w, http.StatusOK, d, err)
	}))
	mux.HandleFunc("PUT /api/v1/workflows/{id}/draft", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SaveFlowDraftRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Flows.SaveWorkflowDraft(r.Context(), r.PathValue("id"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("DELETE /api/v1/workflows/{id}/draft", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		return noContent(w, a.deps.Flows.DiscardWorkflowDraft(r.Context(), r.PathValue("id")))
	}))
	mux.HandleFunc("POST /api/v1/workflows/{id}/publish", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Flows.PublishWorkflow(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/workflows/{id}/versions/{version}/duplicate", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil {
			return workflows.ErrNotFound
		}
		v, err := a.deps.Flows.DuplicateWorkflowVersion(r.Context(), r.PathValue("id"), n)
		return reply(w, http.StatusCreated, v, err)
	}))
	mux.HandleFunc("POST /api/v1/workflows/{id}/make-default", a.flows(func(w http.ResponseWriter, r *http.Request) error {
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
		if err := a.deps.Flows.SetSpaceWorkflow(r.Context(), r.PathValue("id"), req.FlowID); err != nil {
			return err
		}
		f, err := a.deps.Flows.ResolveSpace(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, f, err)
	}))
	mux.HandleFunc("GET /api/v1/spaces/{id}/elaboration-prompt", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Flows.ResolveSpaceElaborationSkill(r.Context(), r.PathValue("id"))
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
		if err := a.deps.Flows.SetSpaceElaborationSkill(r.Context(), r.PathValue("id"), req.Key); err != nil {
			return err
		}
		v, err := a.deps.Flows.ResolveSpaceElaborationSkill(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("GET /api/v1/stories/{id}/flow", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		f, err := a.deps.Flows.ResolveStory(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, f, err)
	}))
	mux.HandleFunc("PUT /api/v1/stories/{id}/flow", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SetFlowRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		if err := a.deps.Flows.SetStoryWorkflow(r.Context(), r.PathValue("id"), req.FlowID); err != nil {
			return err
		}
		f, err := a.deps.Flows.ResolveStory(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, f, err)
	}))

	mux.HandleFunc("GET /api/v1/skills", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		list, err := a.deps.Flows.ListSkills(r.Context())
		return reply(w, http.StatusOK, list, err)
	}))
	mux.HandleFunc("POST /api/v1/skills", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CreatePromptRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		d, err := a.deps.Flows.CreateSkill(r.Context(), req)
		return reply(w, http.StatusCreated, d, err)
	}))
	mux.HandleFunc("GET /api/v1/skills/{key}", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		d, err := a.deps.Flows.GetSkill(r.Context(), r.PathValue("key"))
		return reply(w, http.StatusOK, d, err)
	}))
	mux.HandleFunc("PUT /api/v1/skills/{key}/draft", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SavePromptDraftRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Flows.SaveSkillDraft(r.Context(), r.PathValue("key"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/skills/{key}/publish", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Flows.PublishSkill(r.Context(), r.PathValue("key"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/skills/{key}/versions/{version}/duplicate", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil {
			return workflows.ErrNotFound
		}
		v, err := a.deps.Flows.DuplicateSkillVersion(r.Context(), r.PathValue("key"), n)
		return reply(w, http.StatusCreated, v, err)
	}))
	mux.HandleFunc("POST /api/v1/skills/{key}/versions/{version}/render", a.flows(func(w http.ResponseWriter, r *http.Request) error {
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil {
			return workflows.ErrNotFound
		}
		var req contracts.RenderPromptRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Flows.PreviewSkill(r.Context(), r.PathValue("key"), n, req)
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
	var invalid *workflows.InvalidWorkflowError
	switch {
	case errors.As(err, &bad):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, bad.Error(), requestID(a.deps))
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusUnprocessableEntity, contracts.FlowValidationError{
			Code: CodeInvalidFlow, Message: invalid.Error(), RequestID: requestID(a.deps), Issues: invalid.Issues,
		})
	case errors.Is(err, workflows.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, workflows.ErrForbidden):
		writeErrorMessage(w, http.StatusForbidden, CodeForbidden, err.Error(), requestID(a.deps))
	case errors.Is(err, workflows.ErrInvalid):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
	case errors.Is(err, workflows.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
	default:
		a.log.Error("flow operation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	}
}

// CodeInvalidFlow is the code of the 422 for a definition that does not validate.
const CodeInvalidFlow = "invalid_flow"
