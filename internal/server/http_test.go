package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/server"
	"dor/internal/work"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

var leaseUntil = time.Date(2026, 9, 30, 10, 0, 30, 0, time.UTC)

type fakeQueue struct {
	claim     func(runnerID string) (*work.Lease, error)
	heartbeat func(workItemID, runnerID string) (*work.Lease, error)
	complete  func(work.ResultSubmission) (work.Receipt, error)
	fail      func(work.FailureSubmission) error
}

func (f *fakeQueue) Claim(_ context.Context, runnerID string) (*work.Lease, error) {
	return f.claim(runnerID)
}

func (f *fakeQueue) Heartbeat(_ context.Context, workItemID, runnerID string) (*work.Lease, error) {
	return f.heartbeat(workItemID, runnerID)
}

func (f *fakeQueue) Complete(_ context.Context, sub work.ResultSubmission) (work.Receipt, error) {
	return f.complete(sub)
}

func (f *fakeQueue) Fail(_ context.Context, sub work.FailureSubmission) error {
	return f.fail(sub)
}

func handler(q *fakeQueue) http.Handler {
	if q == nil {
		q = &fakeQueue{}
	}
	return server.NewHandler(server.Deps{Queue: q, NewRequestID: func() string { return "req-1" }})
}

func do(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func assertError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	assert.Equal(t, status, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var body contracts.ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	assert.Equal(t, code, body.Code)
	assert.Equal(t, "req-1", body.RequestID)
	assert.Equal(t, "req-1", rec.Header().Get("X-Request-ID"))
}

func TestHealthz(t *testing.T) {
	rec := do(t, handler(nil), http.MethodGet, "/healthz", "", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok\n", rec.Body.String())
}

func TestRunnerRoutesRejectOtherMethods(t *testing.T) {
	h := handler(nil)
	for _, path := range []string{"/runner/v1/next-action", "/runner/v1/heartbeat", "/runner/v1/result", "/runner/v1/failure"} {
		rec := do(t, h, http.MethodGet, path, "", nil)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, path)
	}
}

func TestNextActionNoWork(t *testing.T) {
	var gotRunner string
	q := &fakeQueue{claim: func(runnerID string) (*work.Lease, error) {
		gotRunner = runnerID
		return nil, work.ErrNoWork
	}}
	rec := do(t, handler(q), http.MethodPost, "/runner/v1/next-action", `{"runner_id":"r1"}`, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Empty(t, rec.Body.String())
	assert.Equal(t, "r1", gotRunner)
}

func TestNextActionReturnsLease(t *testing.T) {
	q := &fakeQueue{claim: func(runnerID string) (*work.Lease, error) {
		return &work.Lease{WorkItemID: "w1", RunnerID: runnerID, Kind: "agent", ExpiresAt: leaseUntil, InputGitCommit: "abc123", Attempt: 2}, nil
	}}
	rec := do(t, handler(q), http.MethodPost, "/runner/v1/next-action", `{"runner_id":"r1"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var action contracts.RunnerAction
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &action))
	assert.Equal(t, contracts.RunnerAction{ID: "w1", Kind: "agent", LeaseExpiresAt: leaseUntil, InputGitCommit: "abc123", Attempt: 2}, action)
}

// The server response must be understood by the public runner client.
func TestNextActionContractWithClient(t *testing.T) {
	q := &fakeQueue{claim: func(runnerID string) (*work.Lease, error) {
		if runnerID != "r1" {
			return nil, work.ErrNoWork
		}
		return &work.Lease{WorkItemID: "w1", RunnerID: runnerID, Kind: "tool", ExpiresAt: leaseUntil, InputGitCommit: "abc123", Attempt: 1}, nil
	}}
	ts := httptest.NewServer(handler(q))
	defer ts.Close()

	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)

	action, err := api.NextAction(context.Background(), "r1")
	require.NoError(t, err)
	require.NotNil(t, action)
	assert.Equal(t, "w1", action.ID)
	assert.Equal(t, "tool", action.Kind)
	assert.Equal(t, "abc123", action.InputGitCommit)

	action, err = api.NextAction(context.Background(), "r2")
	require.NoError(t, err)
	assert.Nil(t, action)
}

func TestNextActionInvalidRequest(t *testing.T) {
	q := &fakeQueue{claim: func(string) (*work.Lease, error) {
		t.Fatal("queue must not be called for an invalid request")
		return nil, nil
	}}
	h := handler(q)
	for name, body := range map[string]string{
		"malformed json":    `{"runner_id":`,
		"missing runner_id": `{}`,
		"empty runner_id":   `{"runner_id":""}`,
		"unknown field":     `{"runner_id":"r1","admin":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			assertError(t, do(t, h, http.MethodPost, "/runner/v1/next-action", body, nil), http.StatusBadRequest, server.CodeInvalidRequest)
		})
	}
}

func TestHeartbeat(t *testing.T) {
	q := &fakeQueue{heartbeat: func(workItemID, runnerID string) (*work.Lease, error) {
		if runnerID != "r1" {
			return nil, work.ErrLeaseNotHeld
		}
		if workItemID == "old" {
			return nil, work.ErrLeaseExpired
		}
		return &work.Lease{WorkItemID: workItemID, RunnerID: runnerID, ExpiresAt: leaseUntil}, nil
	}}
	h := handler(q)

	rec := do(t, h, http.MethodPost, "/runner/v1/heartbeat", `{"runner_id":"r1","work_item_id":"w1"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp contracts.HeartbeatResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, leaseUntil, resp.LeaseExpiresAt)

	assertError(t, do(t, h, http.MethodPost, "/runner/v1/heartbeat", `{"runner_id":"r1","work_item_id":"old"}`, nil), http.StatusConflict, server.CodeLeaseExpired)
	assertError(t, do(t, h, http.MethodPost, "/runner/v1/heartbeat", `{"runner_id":"r2","work_item_id":"w1"}`, nil), http.StatusConflict, server.CodeLeaseNotHeld)
	assertError(t, do(t, h, http.MethodPost, "/runner/v1/heartbeat", `{"runner_id":"r1"}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
}

const resultBody = `{"runner_id":"r1","work_item_id":"w1","input_git_commit":"abc123","output":{"summary":"ok"}}`

func TestResultRequiresIdempotencyKey(t *testing.T) {
	q := &fakeQueue{complete: func(work.ResultSubmission) (work.Receipt, error) {
		t.Fatal("queue must not be called without Idempotency-Key")
		return work.Receipt{}, nil
	}}
	rec := do(t, handler(q), http.MethodPost, "/runner/v1/result", resultBody, nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeIdempotencyKeyRequired)
}

func TestResultAccepted(t *testing.T) {
	var got work.ResultSubmission
	q := &fakeQueue{complete: func(sub work.ResultSubmission) (work.Receipt, error) {
		got = sub
		return work.Receipt{WorkItemID: sub.WorkItemID, ResultVersion: 1}, nil
	}}
	rec := do(t, handler(q), http.MethodPost, "/runner/v1/result", resultBody, map[string]string{"Idempotency-Key": "k1"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assert.Equal(t, "w1", got.WorkItemID)
	assert.Equal(t, "r1", got.RunnerID)
	assert.Equal(t, "abc123", got.InputGitCommit)
	assert.Equal(t, "k1", got.IdempotencyKey)
	assert.JSONEq(t, `{"summary":"ok"}`, string(got.Output))

	var resp contracts.ResultResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, contracts.ResultResponse{WorkItemID: "w1", ResultVersion: 1}, resp)
}

func TestResultReplayIsReported(t *testing.T) {
	calls := 0
	q := &fakeQueue{complete: func(sub work.ResultSubmission) (work.Receipt, error) {
		calls++
		return work.Receipt{WorkItemID: sub.WorkItemID, ResultVersion: 1, Replayed: calls > 1}, nil
	}}
	h := handler(q)
	headers := map[string]string{"Idempotency-Key": "k1"}
	first := do(t, h, http.MethodPost, "/runner/v1/result", resultBody, headers)
	second := do(t, h, http.MethodPost, "/runner/v1/result", resultBody, headers)

	require.Equal(t, http.StatusOK, first.Code)
	require.Equal(t, http.StatusOK, second.Code)
	var a, b contracts.ResultResponse
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &a))
	require.NoError(t, json.Unmarshal(second.Body.Bytes(), &b))
	assert.Equal(t, a.ResultVersion, b.ResultVersion)
	assert.True(t, b.Replayed)
}

func TestResultErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{work.ErrLeaseExpired, http.StatusConflict, server.CodeLeaseExpired},
		{work.ErrLeaseNotHeld, http.StatusConflict, server.CodeLeaseNotHeld},
		{work.ErrInputMismatch, http.StatusConflict, server.CodeInputMismatch},
		{work.ErrInvalidResult, http.StatusUnprocessableEntity, server.CodeInvalidResult},
		{work.ErrNotFound, http.StatusNotFound, server.CodeNotFound},
		{errors.New("pq: connection refused at 10.0.0.5"), http.StatusInternalServerError, server.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			q := &fakeQueue{complete: func(work.ResultSubmission) (work.Receipt, error) { return work.Receipt{}, tc.err }}
			rec := do(t, handler(q), http.MethodPost, "/runner/v1/result", resultBody, map[string]string{"Idempotency-Key": "k1"})
			assertError(t, rec, tc.status, tc.code)
			assert.NotContains(t, rec.Body.String(), "10.0.0.5", "internal details must not leak")
		})
	}
}

func TestFailure(t *testing.T) {
	var got work.FailureSubmission
	q := &fakeQueue{fail: func(sub work.FailureSubmission) error {
		got = sub
		return nil
	}}
	h := handler(q)
	headers := map[string]string{"Idempotency-Key": "f1"}

	rec := do(t, h, http.MethodPost, "/runner/v1/failure", `{"runner_id":"r1","work_item_id":"w1","error_kind":"tool_crashed","retryable":true}`, headers)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, work.FailureSubmission{WorkItemID: "w1", RunnerID: "r1", ErrorKind: "tool_crashed", Retryable: true}, got)

	// The metrics of an invocation that was cut travel with the failure.
	rec = do(t, h, http.MethodPost, "/runner/v1/failure", `{"runner_id":"r1","work_item_id":"w1","error_kind":"budget_exhausted","metrics":{"cost_usd":0.5,"duration_ms":10,"models_used":["m"]}}`, headers)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, "budget_exhausted", got.ErrorKind)
	assert.JSONEq(t, `{"cost_usd":0.5,"duration_ms":10,"models_used":["m"]}`, string(got.Metrics))

	rec = do(t, h, http.MethodPost, "/runner/v1/failure", `{"runner_id":"r1","work_item_id":"w1"}`, headers)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
}

// The read-only token passes GET and HEAD under /api/v1 and nothing else;
// the full API token and the runner token keep their scope.
func TestReadOnlyAPIToken(t *testing.T) {
	var logs bytes.Buffer
	h := server.NewHandler(server.Deps{
		RunnerToken:      "rt",
		APIToken:         "at",
		ReadOnlyAPIToken: "ro",
		Executions:       fakeExecutions{},
		Logger:           slog.New(slog.NewTextHandler(&logs, nil)),
		NewRequestID:     func() string { return "req-1" },
	})
	ro := map[string]string{"Authorization": "Bearer ro"}
	full := map[string]string{"Authorization": "Bearer at"}
	runner := map[string]string{"Authorization": "Bearer rt"}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := do(t, h, method, "/api/v1/executions", "", ro)
		assert.Equal(t, http.StatusOK, rec.Code, method)
	}
	assert.Contains(t, logs.String(), "principal=api-token-ro")

	// Unnormalized paths pass the prefix check, but the mux answers them with a
	// redirect to the clean path and never with API content.
	for _, path := range []string{"/api/v1/../v1/tasks", "/api/v1//tasks", "/api/v1/./tasks", "/api/v1/executions/.."} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			assert.Equal(t, http.StatusTemporaryRedirect, do(t, h, method, path, "", ro).Code, method+" "+path)
		}
		assertError(t, do(t, h, http.MethodPost, path, "{}", ro), http.StatusForbidden, server.CodeForbidden)
	}
	assert.Contains(t, logs.String(), "path=/api/v1/executions")
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		assertError(t, do(t, h, method, "/api/v1/executions", "{}", ro), http.StatusForbidden, server.CodeForbidden)
	}
	assertError(t, do(t, h, http.MethodGet, "/api/x", "", ro), http.StatusForbidden, server.CodeForbidden)
	assertError(t, do(t, h, http.MethodGet, "/runner/v1/next-action", "", ro), http.StatusUnauthorized, server.CodeUnauthorized)
	assertError(t, do(t, h, http.MethodPost, "/api/v1/executions", "{}", map[string]string{"Authorization": "Bearer nope"}), http.StatusUnauthorized, server.CodeUnauthorized)
	assertError(t, do(t, h, http.MethodPost, "/api/v1/executions", "{}", nil), http.StatusUnauthorized, server.CodeUnauthorized)

	rec := do(t, h, http.MethodPost, "/api/v1/executions", "{}", full)
	assert.NotContains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, rec.Code)
	rec = do(t, h, http.MethodPost, "/runner/v1/next-action", "{}", runner)
	assert.NotContains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, rec.Code)
	assert.NotEqual(t, http.StatusUnauthorized, do(t, h, http.MethodGet, "/api/v1/config", "", nil).Code)
}

// Without any API token the /api/v1 routes stay open, and an empty bearer
// value never matches an unset token.
func TestAPIAuthUnsetTokens(t *testing.T) {
	open := server.NewHandler(server.Deps{NewRequestID: func() string { return "req-1" }})
	assert.NotContains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, do(t, open, http.MethodPost, "/api/v1/executions", "{}", nil).Code)

	onlyRO := server.NewHandler(server.Deps{ReadOnlyAPIToken: "ro", NewRequestID: func() string { return "req-1" }})
	assertError(t, do(t, onlyRO, http.MethodGet, "/api/v1/executions", "", map[string]string{"Authorization": "Bearer "}), http.StatusUnauthorized, server.CodeUnauthorized)
	assertError(t, do(t, onlyRO, http.MethodGet, "/api/v1/executions", "", nil), http.StatusUnauthorized, server.CodeUnauthorized)
}

// fakeExecutions serves an empty task list; the other operations are not reached
// by these tests.
type fakeExecutions struct{}

func (fakeExecutions) Create(context.Context, contracts.CreateExecutionRequest) (contracts.ExecutionView, error) {
	return contracts.ExecutionView{}, errors.New("not used")
}

func (fakeExecutions) Get(context.Context, string) (contracts.ExecutionView, error) {
	return contracts.ExecutionView{}, errors.New("not used")
}

func (fakeExecutions) List(context.Context) []contracts.ExecutionView {
	return []contracts.ExecutionView{}
}

func (fakeExecutions) ResultAccepted(context.Context, string, json.RawMessage) error {
	return errors.New("not used")
}

func (fakeExecutions) FailureRecorded(context.Context, work.FailureSubmission, string) error {
	return errors.New("not used")
}

func (fakeExecutions) Respond(context.Context, string, contracts.ExecutionHumanResponse) (contracts.ExecutionView, error) {
	return contracts.ExecutionView{}, errors.New("not used")
}

// Without a Deps.Logger the read-only path still answers and logs nothing
// visible; the handler must not panic on the log call.
func TestReadOnlyAPITokenWithoutLogger(t *testing.T) {
	h := server.NewHandler(server.Deps{
		ReadOnlyAPIToken: "ro",
		Executions:       fakeExecutions{},
		NewRequestID:     func() string { return "req-1" },
	})
	rec := do(t, h, http.MethodGet, "/api/v1/executions", "", map[string]string{"Authorization": "Bearer ro"})
	assert.Equal(t, http.StatusOK, rec.Code)
}

// A runner that announces agile-v1 gets the new names; one that does not gets
// the old format, whichever format the work item was stored in.
func TestNextActionSpeaksTheFormatOfTheRunner(t *testing.T) {
	const stored = `{"task_id":"T-1","idea_id":"I-1","step_id":"cleanup_idea","cleanup_idea":{"operation_id":"CL-1","idea_id":"I-1","tasks":["T-1"],"unit_branches":["agent_1"]}}`
	current, err := json.Marshal(contracts.RunnerAction{ExecutionID: "T-1", StoryID: "I-1", StepID: contracts.KindCleanupStory,
		CleanupStory: &contracts.CleanupStorySpec{OperationID: "CL-1", StoryID: "I-1", Executions: []string{"T-1"}, TaskBranches: []string{"agent_1"}}})
	require.NoError(t, err)

	for name, payload := range map[string]string{"stored in the old format": stored, "stored in the current one": string(current)} {
		for _, kind := range []string{contracts.KindCleanupStoryLegacy, contracts.KindCleanupStory} {
			q := &fakeQueue{claim: func(runnerID string) (*work.Lease, error) {
				return &work.Lease{WorkItemID: "CL-1", RunnerID: runnerID, Kind: kind, ExpiresAt: leaseUntil, Attempt: 1, Payload: []byte(payload)}, nil
			}}
			h := handler(q)

			rec := do(t, h, http.MethodPost, "/runner/v1/next-action", `{"runner_id":"r1","capabilities":["agent","idea-branches","agile-v1"]}`, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, "cleanup_story", got["kind"], name)
			assert.Equal(t, "cleanup_story", got["step_id"], name)
			assert.Equal(t, "T-1", got["execution_id"], name)
			assert.Equal(t, "I-1", got["story_id"], name)
			spec := got["cleanup_story"].(map[string]any)
			assert.Equal(t, []any{"T-1"}, spec["executions"], name)
			assert.Equal(t, []any{"agent_1"}, spec["task_branches"], name)
			assert.NotContains(t, got, "task_id")

			for _, caps := range []string{`"capabilities":["agent","idea-branches"]`, `"capabilities":[]`, `"x":1`} {
				body := `{"runner_id":"r1",` + caps + `}`
				if strings.HasPrefix(caps, `"x"`) {
					body = `{"runner_id":"r1"}`
				}
				rec = do(t, h, http.MethodPost, "/runner/v1/next-action", body, nil)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				got = nil
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				assert.Equal(t, "cleanup_idea", got["kind"], name+caps)
				assert.Equal(t, "cleanup_idea", got["step_id"], name+caps)
				assert.Equal(t, "T-1", got["task_id"], name+caps)
				assert.Equal(t, "I-1", got["idea_id"], name+caps)
				spec = got["cleanup_idea"].(map[string]any)
				assert.Equal(t, []any{"T-1"}, spec["tasks"], name+caps)
				assert.Equal(t, []any{"agent_1"}, spec["unit_branches"], name+caps)
				assert.NotContains(t, got, "execution_id")
			}
		}
	}
}

// A plan action stored with the legacy prompts: the runner with agile-v1 gets
// the prompts as they are and no "legacy" field; one without it gets the
// legacy prompts in place of them, the old schema and no "legacy" field.
func TestNextActionPlanPromptsFollowTheRunner(t *testing.T) {
	payload, err := json.Marshal(contracts.RunnerAction{StoryID: "I-1", Round: 1, Plan: &contracts.PlanSpec{
		RunID: "R-1", Prompt: "new prompt with `tasks`", StatelessPrompt: "new stateless with `tasks`", SystemPrompt: "new system with subtasks",
		OutputSchema: json.RawMessage(`{"required":["tasks"],"properties":{"tasks":{"items":{"properties":{"subtasks":{},"id":{}},"required":["subtasks"]}}}}`),
		Legacy:       &contracts.LegacyPlanPrompts{Prompt: "old prompt with `units`", StatelessPrompt: "old stateless", SystemPrompt: "old system"},
	}})
	require.NoError(t, err)
	q := &fakeQueue{claim: func(runnerID string) (*work.Lease, error) {
		return &work.Lease{WorkItemID: "W-1", RunnerID: runnerID, Kind: contracts.KindPlan, ExpiresAt: leaseUntil, Attempt: 1, Payload: payload}, nil
	}}
	h := handler(q)
	plan := func(caps string) (map[string]any, string) {
		rec := do(t, h, http.MethodPost, "/runner/v1/next-action", `{"runner_id":"r1","capabilities":`+caps+`}`, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		return got["plan"].(map[string]any), rec.Body.String()
	}

	current, body := plan(`["plan:claude","agile-v1"]`)
	assert.Equal(t, "new prompt with `tasks`", current["prompt"])
	assert.Equal(t, "new stateless with `tasks`", current["stateless_prompt"])
	assert.Equal(t, "new system with subtasks", current["system_prompt"])
	assert.NotContains(t, current, "legacy")
	assert.Contains(t, body, `"tasks"`)

	old, body := plan(`["plan:claude"]`)
	assert.Equal(t, "old prompt with `units`", old["prompt"])
	assert.Equal(t, "old stateless", old["stateless_prompt"])
	assert.Equal(t, "old system", old["system_prompt"])
	assert.NotContains(t, old, "legacy")
	assert.Contains(t, old["output_schema"].(map[string]any)["required"], "units")
	assert.NotContains(t, body, "subtasks")
}

func (fakeExecutions) RetryTaskReport(context.Context, string, string) (contracts.ExecutionView, error) {
	return contracts.ExecutionView{}, errors.New("not used")
}
