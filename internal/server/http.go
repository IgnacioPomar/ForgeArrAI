package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"dor/internal/circuit"
	"dor/internal/version"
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

// capabilityClaimer is implemented by queues that offer each runner only
// the items it announced it can run.
type capabilityClaimer interface {
	ClaimFor(ctx context.Context, runnerID string, caps []string) (*work.Lease, error)
}

// attemptChecker validates trailing publications of an attempt.
type attemptChecker interface {
	CheckAttempt(ctx context.Context, workItemID, runnerID string, attempt int) error
}

// ResultListener is notified of stored results and recorded failures.
// Listeners ignore work items they do not own.
type ResultListener interface {
	ResultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error
	FailureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error
}

// ExecutionService creates and reports development tasks and is notified of
// stored results and failures. Implementations return circuit.ErrNotFound
// and circuit.ErrInvalid.
type ExecutionService interface {
	Create(ctx context.Context, req contracts.CreateExecutionRequest) (contracts.ExecutionView, error)
	Get(ctx context.Context, id string) (contracts.ExecutionView, error)
	List(ctx context.Context) []contracts.ExecutionView
	ResultAccepted(ctx context.Context, workItemID string, output json.RawMessage) error
	FailureRecorded(ctx context.Context, sub work.FailureSubmission, message string) error
	// Respond applies the response of a person to a task waiting for one;
	// it returns circuit.ErrConflict when the task is not waiting.
	Respond(ctx context.Context, id string, resp contracts.ExecutionHumanResponse) (contracts.ExecutionView, error)
	// RetryTaskReport queues the report of a Task again when it failed; it
	// returns circuit.ErrConflict when the Task has none to retry.
	RetryTaskReport(ctx context.Context, id, taskID string) (contracts.ExecutionView, error)
}

type Deps struct {
	Queue       RunnerQueue
	Executions  ExecutionService
	Planning    PlanningService
	Spaces      SpaceService
	Registry    RegistryService
	Flows       FlowService
	Policy      PolicyService
	Selection   SelectionService
	Calibration CalibrationService
	// ExecutionModels are the models a task created through the API may name
	// (the models allowed to the planner); empty: any but claude-fable-5-1.
	ExecutionModels []string
	Logger          *slog.Logger
	// RunnerToken and APIToken, when set, are required as bearer tokens on
	// /runner/v1 and /api/v1 respectively. ReadOnlyAPIToken, when set, is
	// accepted on /api/v1 for GET and HEAD only (the analyst's token).
	RunnerToken      string
	APIToken         string
	ReadOnlyAPIToken string
	// ServerVersion is the version the server was built with, reported to
	// runners; empty means "dev".
	ServerVersion string
	// RunnerDir holds the runner binary offered for download
	// (runner-linux-amd64); empty: none.
	RunnerDir string
	// Web serves the user interface on every path outside the APIs.
	Web http.Handler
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
	mux.HandleFunc("POST /runner/v1/result", a.result)
	mux.HandleFunc("POST /runner/v1/failure", a.failure)
	mux.HandleFunc("POST /runner/v1/events", a.events)
	a.runnerBinaryRoutes(mux)
	mux.HandleFunc("POST /api/v1/executions", a.createExecution)
	mux.HandleFunc("GET /api/v1/executions", a.listExecutions)
	mux.HandleFunc("GET /api/v1/executions/{id}", a.getExecution)
	mux.HandleFunc("POST /api/v1/executions/{id}/respond", a.respondExecution)
	mux.HandleFunc("POST /api/v1/executions/{id}/tasks/{task_id}/report/retry", a.retryTaskReport)
	a.planningRoutes(mux)
	a.spaceRoutes(mux)
	a.registryRoutes(mux)
	a.flowRoutes(mux)
	a.policyRoutes(mux)
	a.selectionRoutes(mux)
	a.calibrationRoutes(mux)
	if deps.Web != nil {
		mux.Handle("GET /", deps.Web)
	}
	return a.authenticate(mux)
}

// listeners returns the services notified of results and failures.
func (a *api) listeners() []ResultListener {
	var ls []ResultListener
	if a.deps.Executions != nil {
		ls = append(ls, a.deps.Executions)
	}
	if a.deps.Planning != nil {
		ls = append(ls, a.deps.Planning)
	}
	return ls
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
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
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
	// Before RunnerSeen: a runner that gets no work must not count as one
	// offering its capabilities.
	if !a.admitRunner(w, r) {
		return
	}
	if a.deps.Planning != nil {
		a.deps.Planning.RunnerSeen(r.Context(), req.RunnerID, req.Capabilities, req.Agents)
	}
	var lease *work.Lease
	var err error
	if cc, ok := a.deps.Queue.(capabilityClaimer); ok && req.Capabilities != nil {
		lease, err = cc.ClaimFor(r.Context(), req.RunnerID, req.Capabilities)
	} else {
		lease, err = a.deps.Queue.Claim(r.Context(), req.RunnerID)
	}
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
	action.Kind = contracts.NormalizeRunnerKind(lease.Kind)
	// The cleanup is a step of its own, named like its kind; a payload stored
	// with the old name has the old step id.
	if action.StepID != action.Kind && contracts.NormalizeRunnerKind(action.StepID) == action.Kind {
		action.StepID = action.Kind
	}
	action.LeaseExpiresAt = lease.ExpiresAt
	action.InputGitCommit = lease.InputGitCommit
	action.Attempt = lease.Attempt
	if a.deps.Planning != nil {
		a.deps.Planning.Leased(r.Context(), lease)
	}
	if contracts.SpeaksAgile(req.Capabilities) {
		if action.Plan != nil && action.Plan.Legacy != nil {
			plan := *action.Plan
			plan.Legacy = nil
			action.Plan = &plan
		}
		writeJSON(w, http.StatusOK, action)
		return
	}
	// A runner without agile-v1 reads the old names (idea, unit).
	body, err := contracts.LegacyRunnerAction(action)
	if err != nil {
		a.log.Error("legacy action", "work_item_id", lease.WorkItemID, "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(body, '\n'))
}

// admitRunner applies version.Admit to the headers of a request for work. When
// the runner may not take work it answers 409 and returns false. Only
// next-action is restricted: a runner can always finish the work it holds.
func (a *api) admitRunner(w http.ResponseWriter, r *http.Request) bool {
	autoUpdate := r.Header.Get(contracts.HeaderRunnerUpdate) == contracts.RunnerUpdateAuto
	err := version.Admit(a.deps.ServerVersion, r.Header.Get(contracts.HeaderRunnerVersion), autoUpdate)
	var code, message string
	switch {
	case err == nil:
		return true
	case errors.Is(err, version.ErrUpdateRequired):
		code, message = CodeRunnerUpdateRequired, "the runner must update to server version "+a.deps.ServerVersion
	case errors.Is(err, version.ErrIncompatible):
		code, message = CodeRunnerVersionIncompatible, "the runner needs the same major version as server "+a.deps.ServerVersion
	default:
		a.log.Error("runner version check failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return false
	}
	writeErrorMessage(w, http.StatusConflict, code, message, requestID(a.deps))
	return false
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
	writeJSON(w, http.StatusOK, contracts.HeartbeatResponse{LeaseExpiresAt: lease.ExpiresAt, Cancel: lease.CancelRequested})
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
	if !receipt.Replayed {
		for _, l := range a.listeners() {
			if err := l.ResultAccepted(r.Context(), req.WorkItemID, req.Output); err != nil {
				// The result is stored; the transition error is reported in
				// logs (planning reconciles it later).
				a.log.Error("transition failed", "work_item_id", req.WorkItemID, "error", err)
			}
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
	if req.Metrics != nil {
		sub.Metrics, _ = json.Marshal(req.Metrics)
	}
	if err := a.deps.Queue.Fail(r.Context(), sub); err != nil {
		a.queueError(w, err)
		return
	}
	for _, l := range a.listeners() {
		if err := l.FailureRecorded(r.Context(), sub, req.Message); err != nil {
			a.log.Error("failure transition failed", "work_item_id", req.WorkItemID, "error", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// events stores transcript lines of the attempt that holds (or held) the
// lease. Lines of an older attempt are rejected.
func (a *api) events(w http.ResponseWriter, r *http.Request) {
	checker, ok := a.deps.Queue.(attemptChecker)
	if a.deps.Planning == nil || !ok {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	var req contracts.EventsRequest
	if err := decode(r, &req); err != nil || req.RunnerID == "" || req.WorkItemID == "" || req.Attempt <= 0 {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	if err := checker.CheckAttempt(r.Context(), req.WorkItemID, req.RunnerID, req.Attempt); err != nil {
		a.queueError(w, err)
		return
	}
	if err := a.deps.Planning.AppendEvents(r.Context(), req.WorkItemID, req.Attempt, req.Events); err != nil {
		a.planningError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) createExecution(w http.ResponseWriter, r *http.Request) {
	if a.deps.Executions == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	var req contracts.CreateExecutionRequest
	if err := decode(r, &req); err != nil {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	// A task created through the API runs outside the selection policy,
	// with the restrictions of its legacy units.
	if err := checkDirectExecution(req, a.deps.ExecutionModels); err != nil {
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
		return
	}
	view, err := a.deps.Executions.Create(r.Context(), req)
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

func (a *api) listExecutions(w http.ResponseWriter, r *http.Request) {
	if a.deps.Executions == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	writeJSON(w, http.StatusOK, a.deps.Executions.List(r.Context()))
}

func (a *api) getExecution(w http.ResponseWriter, r *http.Request) {
	if a.deps.Executions == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	view, err := a.deps.Executions.Get(r.Context(), r.PathValue("id"))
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

// respondExecution applies the answers or the decision of a person to a task
// waiting for one, and lets planning follow the idea of the task (PAUSED →
// IMPLEMENTING, or its end). Accepting a redesign (continue or restart)
// goes through planning, which opens a new planner round for the idea.
func (a *api) respondExecution(w http.ResponseWriter, r *http.Request) {
	if a.deps.Executions == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	var req contracts.ExecutionHumanResponse
	if err := decode(r, &req); err != nil {
		a.fail(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	if req.Budget != nil {
		// Who extends a budget is audited as who edits the policy.
		req.Budget.Author = a.policyAuthor(req.Budget.Author)
	}
	id := r.PathValue("id")
	if d := strings.ToLower(strings.TrimSpace(req.Decision)); d == contracts.DecisionContinue || d == contracts.DecisionRestart {
		// Accepting a redesign brings the idea back to planning, which
		// applies the decision to the task.
		a.planning(func(w http.ResponseWriter, r *http.Request) error {
			view, err := a.deps.Planning.AcceptRedesign(r.Context(), id, req)
			if err == nil {
				writeJSON(w, http.StatusOK, view)
			}
			return err
		})(w, r)
		return
	}
	view, err := a.deps.Executions.Respond(r.Context(), id, req)
	switch {
	case errors.Is(err, circuit.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
		return
	case errors.Is(err, circuit.ErrInvalid):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
		return
	case errors.Is(err, circuit.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
		return
	case err != nil:
		a.log.Error("task response failed", "task_id", id, "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
		return
	}
	if a.deps.Planning != nil {
		if err := a.deps.Planning.ExecutionChanged(r.Context(), id); err != nil {
			a.log.Warn("idea not updated after a task response", "task_id", id, "error", err)
		}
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
	// Answered by next-action only.
	CodeRunnerVersionIncompatible = contracts.CodeRunnerVersionIncompatible
	CodeRunnerUpdateRequired      = contracts.CodeRunnerUpdateRequired
)

// retryTaskReport asks for the report of a Task that failed to be written
// again. The Task is done either way: nothing waits for the report.
func (a *api) retryTaskReport(w http.ResponseWriter, r *http.Request) {
	if a.deps.Executions == nil {
		a.fail(w, http.StatusNotImplemented, "not_implemented")
		return
	}
	id := r.PathValue("id")
	view, err := a.deps.Executions.RetryTaskReport(r.Context(), id, r.PathValue("task_id"))
	switch {
	case errors.Is(err, circuit.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, circuit.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
	case err != nil:
		a.log.Error("task report retry failed", "task_id", id, "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	default:
		writeJSON(w, http.StatusAccepted, view)
	}
}
