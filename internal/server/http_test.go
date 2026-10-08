package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/feature"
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

type fakeFeatures struct {
	artifact func(featureID, kind string) (server.Artifact, error)
	decide   func(featureID string, expectedVersion int, key string, req contracts.DecisionRequest) (contracts.DecisionResponse, error)
}

func (f *fakeFeatures) Artifact(_ context.Context, featureID, kind string) (server.Artifact, error) {
	return f.artifact(featureID, kind)
}

func (f *fakeFeatures) Decide(_ context.Context, featureID string, expectedVersion int, key string, req contracts.DecisionRequest) (contracts.DecisionResponse, error) {
	return f.decide(featureID, expectedVersion, key, req)
}

func handler(q *fakeQueue, f *fakeFeatures) http.Handler {
	if q == nil {
		q = &fakeQueue{}
	}
	if f == nil {
		f = &fakeFeatures{}
	}
	return server.NewHandler(server.Deps{Queue: q, Features: f, NewRequestID: func() string { return "req-1" }})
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
	rec := do(t, handler(nil, nil), http.MethodGet, "/healthz", "", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok\n", rec.Body.String())
}

func TestRunnerRoutesRejectOtherMethods(t *testing.T) {
	h := handler(nil, nil)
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
	rec := do(t, handler(q, nil), http.MethodPost, "/runner/v1/next-action", `{"runner_id":"r1"}`, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Empty(t, rec.Body.String())
	assert.Equal(t, "r1", gotRunner)
}

func TestNextActionReturnsLease(t *testing.T) {
	q := &fakeQueue{claim: func(runnerID string) (*work.Lease, error) {
		return &work.Lease{WorkItemID: "w1", RunnerID: runnerID, Kind: "agent", ExpiresAt: leaseUntil, InputGitCommit: "abc123", Attempt: 2}, nil
	}}
	rec := do(t, handler(q, nil), http.MethodPost, "/runner/v1/next-action", `{"runner_id":"r1"}`, nil)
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
	ts := httptest.NewServer(handler(q, nil))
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
	h := handler(q, nil)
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
	h := handler(q, nil)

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
	rec := do(t, handler(q, nil), http.MethodPost, "/runner/v1/result", resultBody, nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeIdempotencyKeyRequired)
}

func TestResultAccepted(t *testing.T) {
	var got work.ResultSubmission
	q := &fakeQueue{complete: func(sub work.ResultSubmission) (work.Receipt, error) {
		got = sub
		return work.Receipt{WorkItemID: sub.WorkItemID, ResultVersion: 1}, nil
	}}
	rec := do(t, handler(q, nil), http.MethodPost, "/runner/v1/result", resultBody, map[string]string{"Idempotency-Key": "k1"})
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
	h := handler(q, nil)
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
			rec := do(t, handler(q, nil), http.MethodPost, "/runner/v1/result", resultBody, map[string]string{"Idempotency-Key": "k1"})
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
	h := handler(q, nil)
	headers := map[string]string{"Idempotency-Key": "f1"}

	rec := do(t, h, http.MethodPost, "/runner/v1/failure", `{"runner_id":"r1","work_item_id":"w1","error_kind":"tool_crashed","retryable":true}`, headers)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, work.FailureSubmission{WorkItemID: "w1", RunnerID: "r1", ErrorKind: "tool_crashed", Retryable: true}, got)

	rec = do(t, h, http.MethodPost, "/runner/v1/failure", `{"runner_id":"r1","work_item_id":"w1"}`, headers)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
}

func TestArtifactHasETag(t *testing.T) {
	f := &fakeFeatures{artifact: func(featureID, kind string) (server.Artifact, error) {
		if featureID != "F1" || kind != "pbi" {
			return server.Artifact{}, feature.ErrNotFound
		}
		return server.Artifact{Kind: kind, Version: 2, Commit: "c0ffee", Body: []byte(`{"title":"PBI"}`)}, nil
	}}
	h := handler(nil, f)

	rec := do(t, h, http.MethodGet, "/api/v1/features/F1/artifacts/pbi", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, `"c0ffee"`, rec.Header().Get("ETag"))
	assert.Equal(t, "2", rec.Header().Get("X-Artifact-Version"))
	assert.Equal(t, "c0ffee", rec.Header().Get("X-Git-Commit"))
	body, _ := io.ReadAll(rec.Body)
	assert.JSONEq(t, `{"title":"PBI"}`, string(body))

	assertError(t, do(t, h, http.MethodGet, "/api/v1/features/F1/artifacts/plan", "", nil), http.StatusNotFound, server.CodeNotFound)
}

const decisionBody = `{"artifact_kind":"pbi","version":2,"verdict":"approve"}`

func TestDecisionPreconditions(t *testing.T) {
	var gotVersion int
	var gotKey string
	var gotReq contracts.DecisionRequest
	f := &fakeFeatures{decide: func(featureID string, expected int, key string, req contracts.DecisionRequest) (contracts.DecisionResponse, error) {
		gotVersion, gotKey, gotReq = expected, key, req
		if expected != 7 {
			return contracts.DecisionResponse{}, feature.ErrVersionConflict
		}
		return contracts.DecisionResponse{FeatureID: featureID, FeatureVersion: 8}, nil
	}}
	h := handler(nil, f)
	path := "/api/v1/features/F1/decisions"

	t.Run("missing If-Match", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, decisionBody, map[string]string{"Idempotency-Key": "d1"})
		assertError(t, rec, http.StatusPreconditionRequired, server.CodePreconditionRequired)
	})

	t.Run("missing both headers reports the precondition first", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, decisionBody, nil)
		assertError(t, rec, http.StatusPreconditionRequired, server.CodePreconditionRequired)
	})

	t.Run("missing Idempotency-Key", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, decisionBody, map[string]string{"If-Match": `"7"`})
		assertError(t, rec, http.StatusBadRequest, server.CodeIdempotencyKeyRequired)
	})

	t.Run("stale If-Match", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, decisionBody, map[string]string{"If-Match": `"6"`, "Idempotency-Key": "d1"})
		assertError(t, rec, http.StatusPreconditionFailed, server.CodeVersionConflict)
	})

	t.Run("malformed If-Match", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, decisionBody, map[string]string{"If-Match": "seven", "Idempotency-Key": "d1"})
		assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	})

	t.Run("invalid verdict", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, `{"artifact_kind":"pbi","version":2,"verdict":"maybe"}`, map[string]string{"If-Match": `"7"`, "Idempotency-Key": "d1"})
		assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	})

	t.Run("missing exact version", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, `{"artifact_kind":"pbi","verdict":"approve"}`, map[string]string{"If-Match": `"7"`, "Idempotency-Key": "d1"})
		assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	})

	t.Run("accepted", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, path, decisionBody, map[string]string{"If-Match": `"7"`, "Idempotency-Key": "d1"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, 7, gotVersion)
		assert.Equal(t, "d1", gotKey)
		assert.Equal(t, contracts.DecisionRequest{ArtifactKind: "pbi", Version: 2, Verdict: "approve"}, gotReq)
		assert.Equal(t, `"8"`, rec.Header().Get("ETag"))
		var resp contracts.DecisionResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, contracts.DecisionResponse{FeatureID: "F1", FeatureVersion: 8}, resp)
	})
}
