package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"dor/internal/policy"
	"dor/pkg/contracts"
)

// PolicyService serves the selection policy. Implementations return the
// errors of package policy: ErrNotFound, ErrInvalid (*InvalidPolicyError for
// a policy that cannot be published) and ErrConflict.
type PolicyService interface {
	Active(ctx context.Context) (contracts.SelectionPolicyVersionView, error)
	Draft(ctx context.Context) (contracts.SelectionPolicyVersionView, error)
	Versions(ctx context.Context) ([]contracts.SelectionPolicyVersionView, error)
	SaveDraft(ctx context.Context, p contracts.SelectionPolicy, author string) (contracts.SelectionPolicyVersionView, error)
	DiscardDraft(ctx context.Context) error
	Publish(ctx context.Context, author string) (contracts.SelectionPolicyVersionView, error)
	Preview(ctx context.Context, p *contracts.SelectionPolicy, a contracts.UnitAssessment) (contracts.SelectionPolicyPreviewResponse, error)
}

// CodeInvalidPolicy is the code of the 422 for a policy that does not validate.
const CodeInvalidPolicy = "invalid_policy"

func (a *api) policyRoutes(mux *http.ServeMux) {
	const base = "/api/v1/selection-policy"
	mux.HandleFunc("GET "+base, a.policy(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Policy.Active(r.Context())
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("GET "+base+"/versions", a.policy(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Policy.Versions(r.Context())
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("GET "+base+"/draft", a.policy(func(w http.ResponseWriter, r *http.Request) error {
		v, err := a.deps.Policy.Draft(r.Context())
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("PUT "+base+"/draft", a.policy(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SaveSelectionPolicyDraftRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Policy.SaveDraft(r.Context(), req.Policy, a.policyAuthor(req.Author))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("DELETE "+base+"/draft", a.policy(func(w http.ResponseWriter, r *http.Request) error {
		return noContent(w, a.deps.Policy.DiscardDraft(r.Context()))
	}))
	mux.HandleFunc("POST "+base+"/publish", a.policy(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.PublishSelectionPolicyRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		v, err := a.deps.Policy.Publish(r.Context(), a.policyAuthor(req.Author))
		return reply(w, http.StatusOK, v, err)
	}))
	mux.HandleFunc("POST "+base+"/preview", a.policy(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.SelectionPolicyPreviewRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		resp, err := a.deps.Policy.Preview(r.Context(), req.Policy, req.Assessment)
		return reply(w, http.StatusOK, resp, err)
	}))
}

// policy adapts a handler that returns an error to the API error format.
func (a *api) policy(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.deps.Policy == nil {
			a.fail(w, http.StatusNotImplemented, "not_implemented")
			return
		}
		if err := h(w, r); err != nil {
			a.policyError(w, err)
		}
	}
}

func (a *api) policyError(w http.ResponseWriter, err error) {
	var bad badRequestError
	var invalid *policy.InvalidPolicyError
	switch {
	case errors.As(err, &bad):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, bad.Error(), requestID(a.deps))
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusUnprocessableEntity, contracts.SelectionPolicyValidationError{
			Code: CodeInvalidPolicy, Message: invalid.Error(), RequestID: requestID(a.deps), Problems: invalid.Problems,
		})
	case errors.Is(err, policy.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, policy.ErrInvalid):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
	case errors.Is(err, policy.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
	default:
		a.log.Error("selection policy operation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	}
}

// TokenAuthor is the principal recorded for callers authenticated with the
// shared API token. The platform has no per-user identity yet (follow-up:
// the auth unit); until then the only verified fact is "holds the token".
const TokenAuthor = "api-token"

// policyAuthor returns the author to audit. With the API token enabled the
// verified principal is the token holder and the name sent in the body is
// kept only as an unverified label; without it the body is all there is.
func (a *api) policyAuthor(declared string) string {
	declared = cleanAuthor(declared)
	if a.deps.APIToken == "" {
		return declared
	}
	if declared == "" {
		return TokenAuthor
	}
	return TokenAuthor + " (declared: " + declared + ")"
}

// maxAuthorRunes caps the declared name.
const maxAuthorRunes = 64

// cleanAuthor makes a client-supplied name safe to audit and log: printable
// characters only (no control characters or newlines), no parentheses (they
// could fake the "(declared: ...)" format) and at most maxAuthorRunes.
func cleanAuthor(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if !unicode.IsPrint(r) || r == '(' || r == ')' {
			continue
		}
		if n == maxAuthorRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
