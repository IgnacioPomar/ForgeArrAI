package server

import (
	"net/http"

	"dor/pkg/contracts"
)

// elaborationRoutes serves the elaboration conversation of a story. Every
// handler answers with the whole conversation, so the web UI refreshes from
// one response. The prompt of the notebook is served with the flows
// (flows.go).
func (a *api) elaborationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/stories/{id}/chat", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Planning.GetChat(r.Context(), r.PathValue("id"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/stories/{id}/chat", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.StartChatRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Planning.StartChat(r.Context(), r.PathValue("id"), req)
		return reply(w, http.StatusCreated, v, err)
	}))
	mux.HandleFunc("POST /api/v1/stories/{id}/chat/messages", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.PostChatMessageRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Planning.PostMessage(r.Context(), r.PathValue("id"), r.Header.Get("Idempotency-Key"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/stories/{id}/chat/messages/{mid}/retry", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.RetryChatMessageRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Planning.RetryMessage(r.Context(), r.PathValue("id"), r.PathValue("mid"), r.Header.Get("Idempotency-Key"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/stories/{id}/chat/messages/{mid}/cancel", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Planning.CancelMessage(r.Context(), r.PathValue("id"), r.PathValue("mid"))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST /api/v1/stories/{id}/chat/drafts", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SaveDraftRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Planning.SaveDraft(r.Context(), r.PathValue("id"), req)
		return reply(w, http.StatusCreated, v, err)
	}))
	mux.HandleFunc("POST /api/v1/stories/{id}/chat/drafts/{did}/apply", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.ApplyDraftRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Planning.ApplyDraft(r.Context(), r.PathValue("id"), r.PathValue("did"), req)
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("PUT /api/v1/stories/{id}/chat/prompt", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SetChatPromptRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Planning.SetChatPrompt(r.Context(), r.PathValue("id"), req)
		return reply(w, http.StatusOK, v, err)
	}))
}
