package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"dor/internal/circuit"
	"dor/internal/feature"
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

// attemptHeartbeater is implemented by queues that can check the attempt of
// a heartbeat, so a stale attempt cannot renew a newer lease.
type attemptHeartbeater interface {
	HeartbeatAttempt(ctx context.Context, workItemID, runnerID string, attempt int) (*work.Lease, error)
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

// TaskService creates and reports development tasks and is notified of
// stored results and failures. Implementations return circuit.ErrNotFound
// and circuit.ErrInvalid.
type TaskService interface {
	Create(ctx context.Context, req contracts.CreateTaskRequest) (contracts.TaskView, error)
	Get(ctx context.Context, id string) (contracts.TaskView, error)
	List(ctx context.Context) []contracts.TaskView
	ResultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error
	FailureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error
}

type Deps struct {
	Queue    RunnerQueue
	Features FeatureService
	Tasks    TaskService
	Logger   *slog.Logger
	// NewRequestID returns the id echoed in X-Request-ID and error bodies.
	NewRequestID func() string
}

type api struct {
	deps Deps
	log  *slog.Logger
}

// NewHandler exposes the HTTP API. Operations whose dependency is missing
// answer 501.
func NewHandler(deps Deps) http.Handler {
	a := &api{deps: deps, log: deps.Logger}
	if a.log == nil {
		a.log = slog.New(slog.DiscardHandler)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("POST /runner/v1/next-action", a.nextAction)
	mux.HandleFunc("POST /runner/v1/heartbeat", a.heartbeat)
	mux.HandleFunc("POST /runner/v1/checkpoint", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /runner/v1/result", a.result)
	mux.HandleFunc("POST /runner/v1/failure", a.failure)
	mux.HandleFunc("GET /api/v1/features/{id}/artifacts/{kind}", a.artifact)
	mux.HandleFunc("POST /api/v1/features/{id}/decisions", a.decide)
	mux.HandleFunc("POST /api/v1/tasks", a.createTask)
	mux.HandleFunc("GET /api/v1/tasks", a.listTasks)
	mux.HandleFunc("GET /api/v1/tasks/{id}", a.getTask)
	return mux
}

func requestID(deps Deps) string {
	if deps.NewRequestID == nil {
		return ""
	}
	return deps.NewRequestID()
}

func (a *api) fail(w http.ResponseWriter, status int, code string) {
	writeError(w, status, code, requestID(a.deps))
}

// decode reads a strict JSON body: unknown fields are rejected.
func decode(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// queueError maps queue errors to API errors without leaking internals.
func (a *api) queueError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, work.ErrLeaseExpired):
		a.fail(w, http.StatusConflict, CodeLeaseExpired)
	case errors.Is(err, work.ErrLeaseNotHeld):
		a.fail(w, http.StatusConflict, CodeLeaseNotHeld)
	case errors.Is(err, work.ErrInputMismatch):
		a.fail(w, http.StatusConflict, CodeInputMismatch)
	case errors.Is(err, work.ErrInvalidResult):
		a.fail(w, http.StatusUnprocessableEntity, CodeInvalidResult)
	case errors.Is(err, work.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	default:
		a.log.Error("queue operation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	}
}

func (a *api) nextAction(w http.ResponseWriter, r *http.Request) {
	if a.deps.Queue == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	var req contracts.NextActionRequest
	if err := decode(r, &req); err != nil || req.RunnerID == "" {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	lease, err := a.deps.Queue.Claim(r.Context(), req.RunnerID)
	if errors.Is(err, work.ErrNoWork) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		a.queueError(w, err)
		return
	}
	var action contracts.RunnerAction
	if len(lease.Payload) > 0 {
		if err := json.Unmarshal(lease.Payload, &action); err != nil {
			a.log.Error("invalid work item payload", "work_item_id", lease.WorkItemID, "error", err)
			a.fail(w, http.StatusInternalServerError, CodeInternal)
			return
		}
	}
	action.ID = lease.WorkItemID
	action.Kind = lease.Kind
	action.LeaseExpiresAt = lease.ExpiresAt
	action.InputGitCommit = lease.InputGitCommit
	action.Attempt = lease.Attempt
	writeJSON(w, http.StatusOK, action)
}

func (a *api) heartbeat(w http.ResponseWriter, r *http.Request) {
	if a.deps.Queue == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	var req contracts.HeartbeatRequest
	if err := decode(r, &req); err != nil || req.RunnerID == "" || req.WorkItemID == "" {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	var lease *work.Lease
	var err error
	if hb, ok := a.deps.Queue.(attemptHeartbeater); ok {
		lease, err = hb.HeartbeatAttempt(r.Context(), req.WorkItemID, req.RunnerID, req.Attempt)
	} else {
		lease, err = a.deps.Queue.Heartbeat(r.Context(), req.WorkItemID, req.RunnerID)
	}
	if err != nil {
		a.queueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, contracts.HeartbeatResponse{LeaseExpiresAt: lease.ExpiresAt})
}

func (a *api) result(w http.ResponseWriter, r *http.Request) {
	if a.deps.Queue == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		a.fail(w, http.StatusBadRequest, CodeIdempotencyKeyRequired)
		return
	}
	var req contracts.ResultRequest
	if err := decode(r, &req); err != nil || req.RunnerID == "" || req.WorkItemID == "" || len(req.Output) == 0 {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	receipt, err := a.deps.Queue.Complete(r.Context(), work.ResultSubmission{
		WorkItemID:     req.WorkItemID,
		RunnerID:       req.RunnerID,
		Attempt:        req.Attempt,
		InputGitCommit: req.InputGitCommit,
		IdempotencyKey: key,
		Output:         req.Output,
	})
	if err != nil {
		a.queueError(w, err)
		return
	}
	if !receipt.Replayed && a.deps.Tasks != nil {
		if err := a.deps.Tasks.ResultAccepted(r.Context(), req.WorkItemID, req.Output); err != nil {
			// The result is stored; the transition error is reported in logs.
			a.log.Error("task transition failed", "work_item_id", req.WorkItemID, "error", err)
		}
	}
	writeJSON(w, http.StatusOK, contracts.ResultResponse{WorkItemID: receipt.WorkItemID, ResultVersion: receipt.ResultVersion, Replayed: receipt.Replayed})
}

func (a *api) failure(w http.ResponseWriter, r *http.Request) {
	if a.deps.Queue == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	var req contracts.FailureRequest
	if err := decode(r, &req); err != nil || req.RunnerID == "" || req.WorkItemID == "" || req.ErrorKind == "" {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	sub := work.FailureSubmission{WorkItemID: req.WorkItemID, RunnerID: req.RunnerID, Attempt: req.Attempt, ErrorKind: req.ErrorKind, Retryable: req.Retryable}
	if err := a.deps.Queue.Fail(r.Context(), sub); err != nil {
		a.queueError(w, err)
		return
	}
	if a.deps.Tasks != nil {
		if err := a.deps.Tasks.FailureRecorded(r.Context(), sub, req.Message); err != nil {
			a.log.Error("task failure transition failed", "work_item_id", req.WorkItemID, "error", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) artifact(w http.ResponseWriter, r *http.Request) {
	if a.deps.Features == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	art, err := a.deps.Features.Artifact(r.Context(), r.PathValue("id"), r.PathValue("kind"))
	if errors.Is(err, feature.ErrNotFound) {
		a.fail(w, http.StatusNotFound, CodeNotFound)
		return
	}
	if err != nil {
		a.log.Error("artifact read failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", strconv.Quote(art.Commit))
	w.Header().Set("X-Artifact-Version", strconv.Itoa(art.Version))
	w.Header().Set("X-Git-Commit", art.Commit)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(art.Body)
}

func (a *api) decide(w http.ResponseWriter, r *http.Request) {
	if a.deps.Features == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	ifMatch := r.Header.Get("If-Match")
	if ifMatch == "" {
		a.fail(w, http.StatusPreconditionRequired, CodePreconditionRequired)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		a.fail(w, http.StatusBadRequest, CodeIdempotencyKeyRequired)
		return
	}
	expected, err := strconv.Atoi(strings.Trim(ifMatch, `"`))
	if err != nil {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	var req contracts.DecisionRequest
	if err := decode(r, &req); err != nil || req.ArtifactKind == "" || req.Version <= 0 ||
		(req.Verdict != string(feature.VerdictApprove) && req.Verdict != string(feature.VerdictReject)) {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	resp, err := a.deps.Features.Decide(r.Context(), r.PathValue("id"), expected, key, req)
	switch {
	case errors.Is(err, feature.ErrVersionConflict):
		a.fail(w, http.StatusPreconditionFailed, CodeVersionConflict)
		return
	case errors.Is(err, feature.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
		return
	case err != nil:
		a.log.Error("decision failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	w.Header().Set("ETag", strconv.Quote(strconv.Itoa(resp.FeatureVersion)))
	writeJSON(w, http.StatusOK, resp)
}

func (a *api) createTask(w http.ResponseWriter, r *http.Request) {
	if a.deps.Tasks == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	var req contracts.CreateTaskRequest
	if err := decode(r, &req); err != nil {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	view, err := a.deps.Tasks.Create(r.Context(), req)
	if errors.Is(err, circuit.ErrInvalid) {
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
		return
	}
	if err != nil {
		a.log.Error("task creation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (a *api) listTasks(w http.ResponseWriter, r *http.Request) {
	if a.deps.Tasks == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	writeJSON(w, http.StatusOK, a.deps.Tasks.List(r.Context()))
}

func (a *api) getTask(w http.ResponseWriter, r *http.Request) {
	if a.deps.Tasks == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	view, err := a.deps.Tasks.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, circuit.ErrNotFound) {
		a.fail(w, http.StatusNotFound, CodeNotFound)
		return
	}
	if err != nil {
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	writeJSON(w, http.StatusOK, view)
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
