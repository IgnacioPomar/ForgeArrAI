package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/server"
	"dor/internal/work"
	"dor/pkg/client"
	"dor/pkg/contracts"
)

const (
	serverVer     = "1.2.20261204+0123abcd"
	sameMajorVer  = "1.3.20261201+89abcdef"
	otherMajorVer = "2.2.20261204+0123abcd"
)

// versionQueue counts the claims and accepts everything a runner publishes.
func versionQueue(claims *int) *fakeQueue {
	lease := &work.Lease{WorkItemID: "wi-1", Kind: "tool", Attempt: 1, ExpiresAt: leaseUntil}
	return &fakeQueue{
		claim:     func(string) (*work.Lease, error) { *claims++; return lease, nil },
		heartbeat: func(string, string) (*work.Lease, error) { return lease, nil },
		complete:  func(work.ResultSubmission) (work.Receipt, error) { return work.Receipt{ResultVersion: 1}, nil },
		fail:      func(work.FailureSubmission) error { return nil },
	}
}

func versionedRunner(t *testing.T, serverVersion string, q server.RunnerQueue, planning server.PlanningService, runnerVersion string, autoUpdate bool) *client.Runner {
	t.Helper()
	ts := httptest.NewServer(server.NewHandler(server.Deps{Queue: q, Planning: planning, ServerVersion: serverVersion}))
	t.Cleanup(ts.Close)
	api, err := client.NewRunner(ts.URL, ts.Client())
	require.NoError(t, err)
	return api.WithVersion(runnerVersion, autoUpdate)
}

func TestNextActionByRunnerVersion(t *testing.T) {
	tests := []struct {
		name       string
		server     string
		runner     string
		autoUpdate bool
		wantCode   string // empty: work is given
	}{
		{"dev server, versioned runner", "dev", sameMajorVer, false, ""},
		{"dev server, dev runner", "dev", "dev", false, ""},
		{"server without version, auto-updating runner", "", otherMajorVer, true, ""},
		{"versioned server, dev runner", serverVer, "dev", false, contracts.CodeRunnerVersionIncompatible},
		{"other major", serverVer, otherMajorVer, false, contracts.CodeRunnerVersionIncompatible},
		{"other major, auto-update", serverVer, otherMajorVer, true, contracts.CodeRunnerVersionIncompatible},
		{"same major, auto-update off", serverVer, sameMajorVer, false, ""},
		{"same major, auto-update on, other version", serverVer, sameMajorVer, true, contracts.CodeRunnerUpdateRequired},
		{"same version, auto-update on", serverVer, serverVer, true, ""},
		{"server major out of range", "99999999999999999999.0.20261204+0123abcd", serverVer, false, contracts.CodeRunnerVersionIncompatible},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims := 0
			api := versionedRunner(t, tt.server, versionQueue(&claims), nil, tt.runner, tt.autoUpdate)
			action, err := api.NextAction(context.Background(), "r1")
			if tt.wantCode == "" {
				require.NoError(t, err)
				require.NotNil(t, action)
				assert.Equal(t, "wi-1", action.ID)
				assert.Equal(t, 1, claims)
				return
			}
			var apiErr *client.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusConflict, apiErr.Status)
			assert.Equal(t, tt.wantCode, apiErr.Code)
			assert.Contains(t, apiErr.Message, tt.server)
			assert.Equal(t, tt.wantCode == contracts.CodeRunnerUpdateRequired, client.IsUpdateRequired(err))
			assert.Equal(t, tt.wantCode == contracts.CodeRunnerVersionIncompatible, client.IsVersionIncompatible(err))
			assert.Nil(t, action)
			assert.Zero(t, claims, "the queue must not be touched")
		})
	}
}

func TestNextActionRejectsRequestWithoutVersionHeader(t *testing.T) {
	claims := 0
	h := server.NewHandler(server.Deps{Queue: versionQueue(&claims), ServerVersion: serverVer, NewRequestID: func() string { return "req-1" }})
	rec := do(t, h, http.MethodPost, "/runner/v1/next-action", `{"runner_id":"r1"}`, nil)
	assertError(t, rec, http.StatusConflict, server.CodeRunnerVersionIncompatible)
	assert.Zero(t, claims)
}

// A runner receives work, and completes it, with the same major and
// auto-update off.
func TestSameMajorRunnerCompletesWork(t *testing.T) {
	claims := 0
	api := versionedRunner(t, serverVer, versionQueue(&claims), nil, sameMajorVer, false)
	action, err := api.NextAction(context.Background(), "r1")
	require.NoError(t, err)
	require.NotNil(t, action)
	receipt, err := api.Result(context.Background(), contracts.ResultRequest{RunnerID: "r1", WorkItemID: action.ID, Attempt: action.Attempt, Output: json.RawMessage(`{}`)})
	require.NoError(t, err)
	assert.EqualValues(t, 1, receipt.ResultVersion)
}

// versionPlanning records who was seen asking for work and the events stored.
type versionPlanning struct {
	server.PlanningService
	seen, events int
}

func (p *versionPlanning) ResultAccepted(context.Context, string, json.RawMessage) error { return nil }

func (p *versionPlanning) FailureRecorded(context.Context, work.FailureSubmission, string) error {
	return nil
}

func (p *versionPlanning) RunnerSeen(context.Context, string, []string, []contracts.AgentInfo) {
	p.seen++
}

func (p *versionPlanning) AppendEvents(context.Context, string, int, []contracts.RunEvent) error {
	p.events++
	return nil
}

type checkingQueue struct{ *fakeQueue }

func (checkingQueue) CheckAttempt(context.Context, string, string, int) error { return nil }

// Only next-action is restricted: a runner of any version can finish the work it
// holds.
func TestOtherRunnerRoutesAcceptAnyVersion(t *testing.T) {
	for name, runnerVersion := range map[string]string{"other major": otherMajorVer, "dev": "dev", "outdated auto-update": sameMajorVer} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			claims := 0
			planning := &versionPlanning{}
			api := versionedRunner(t, serverVer, checkingQueue{versionQueue(&claims)}, planning, runnerVersion, true)

			_, err := api.NextAction(ctx, "r1")
			require.Error(t, err)
			assert.Zero(t, planning.seen, "a rejected runner must not be recorded as offering capabilities")

			_, err = api.Heartbeat(ctx, contracts.HeartbeatRequest{RunnerID: "r1", WorkItemID: "wi-1", Attempt: 1})
			require.NoError(t, err)
			_, err = api.Result(ctx, contracts.ResultRequest{RunnerID: "r1", WorkItemID: "wi-1", Attempt: 1, Output: json.RawMessage(`{}`)})
			require.NoError(t, err)
			require.NoError(t, api.Failure(ctx, contracts.FailureRequest{RunnerID: "r1", WorkItemID: "wi-1", Attempt: 1, ErrorKind: "runner_error"}))
			require.NoError(t, api.Events(ctx, contracts.EventsRequest{RunnerID: "r1", WorkItemID: "wi-1", Attempt: 1}))
			assert.Equal(t, 1, planning.events)
		})
	}
}
