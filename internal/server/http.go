package server

import (
	"context"
	"net/http"

	"dor/internal/work"
	"dor/pkg/contracts"
)

// RunnerQueue is the part of work.Queue used by the runner API.
type RunnerQueue interface {
	Claim(ctx context.Context, runnerID string) (*work.Lease, error)
	Heartbeat(ctx context.Context, workItemID, runnerID string) (*work.Lease, error)
	Complete(ctx context.Context, sub work.ResultSubmission) (work.Receipt, error)
	Fail(ctx context.Context, sub work.FailureSubmission) error
}

// Artifact is one version of a dossier document read from the published
// Git commit.
type Artifact struct {
	Kind    string
	Version int
	Commit  string
	Body    []byte
}

// FeatureService serves the user API. Implementations return
// feature.ErrNotFound and feature.ErrVersionConflict.
type FeatureService interface {
	Artifact(ctx context.Context, featureID, kind string) (Artifact, error)
	Decide(ctx context.Context, featureID string, expectedVersion int, idempotencyKey string, req contracts.DecisionRequest) (contracts.DecisionResponse, error)
}

type Deps struct {
	Queue    RunnerQueue
	Features FeatureService
	// NewRequestID returns the id echoed in X-Request-ID and error bodies.
	NewRequestID func() string
}

// NewHandler exposes the HTTP API. Runner and feature operations are wired
// to deps; until implemented they answer 501.
func NewHandler(deps Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	for _, route := range []string{
		"POST /runner/v1/next-action",
		"POST /runner/v1/heartbeat",
		"POST /runner/v1/checkpoint",
		"POST /runner/v1/result",
		"POST /runner/v1/failure",
		"GET /api/v1/features/{id}/artifacts/{kind}",
		"POST /api/v1/features/{id}/decisions",
	} {
		mux.HandleFunc(route, func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotImplemented, "not_implemented", requestID(deps))
		})
	}
	return mux
}

func requestID(deps Deps) string {
	if deps.NewRequestID == nil {
		return ""
	}
	return deps.NewRequestID()
}

// Error codes returned in contracts.ErrorResponse.Code.
const (
	CodeInvalidRequest         = "invalid_request"
	CodeIdempotencyKeyRequired = "idempotency_key_required"
	CodePreconditionRequired   = "precondition_required"
	CodeVersionConflict        = "version_conflict"
	CodeNotFound               = "not_found"
	CodeLeaseExpired           = "lease_expired"
	CodeLeaseNotHeld           = "lease_not_held"
	CodeInputMismatch          = "input_mismatch"
	CodeInvalidResult          = "invalid_result"
	CodeInternal               = "internal"
)
