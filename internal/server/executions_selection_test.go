package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/circuit"
	"dor/internal/server"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// Only the server pins the selection snapshot of a unit (from an approved
// plan): a task request that supplies one is refused and nothing is created,
// whatever it claims (a ready selection with Fable, or a legacy one to skip
// the enforcement). Units without a snapshot are still accepted.
func TestCreateExecutionRefusesASelectionSnapshot(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	executions := circuit.New(q, time.Now)
	h := server.NewHandler(server.Deps{Executions: executions, NewRequestID: func() string { return "req-1" }})

	for _, sel := range []string{
		`{"policy_version": 1, "status": "ready", "model": "claude-fable-5-1", "effort": "max", "budget_enforce": false}`,
		`{"status": "legacy", "legacy": true}`,
	} {
		body := `{"repo_path": "/repo", "spec": "the plan", "tasks": [
			{"id": "a", "title": "A", "spec": "a"},
			{"id": "b", "title": "B", "spec": "b", "selection": ` + sel + `}]}`
		rec := do(t, h, http.MethodPost, "/api/v1/executions", body, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "tasks[1].selection is pinned by the server")
	}
	assert.Empty(t, executions.List(ctx), "no task was created")

	rec := do(t, h, http.MethodPost, "/api/v1/executions", `{"repo_path": "/repo", "spec": "the plan", "tasks": [{"id": "a", "title": "A", "spec": "a", "model": "claude-haiku-5-5"}]}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var view contracts.ExecutionView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	require.Len(t, view.Tasks, 1)
	assert.Nil(t, view.Tasks[0].Selection)
	assert.True(t, view.Tasks[0].Legacy, "a unit without a snapshot runs outside the policy")
}

// A task created through the API runs outside the selection policy with the
// restrictions of its legacy units: leaving the snapshot out does not let a
// request choose Fable, an effort beyond high or a model the server does not
// allow, wherever it names it. Nothing is created.
func TestCreateExecutionRestrictsTasksWithoutSelection(t *testing.T) {
	ctx := context.Background()
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	executions := circuit.New(q, time.Now)
	h := server.NewHandler(server.Deps{Executions: executions, ExecutionModels: []string{"claude-opus-5-5", "claude-haiku-5-5"}, NewRequestID: func() string { return "req-1" }})
	fableFlow := `{"flow_id": "F-1", "version": 1, "definition": {"schema_version": 3, "policy": "untested", "checks": {},
		"unit": [{"id": "implement", "kind": "agent", "prompt": "p@1", "model_by_complexity": {"high": "claude-fable-5-1"}}], "tools": {}}}`

	cases := map[string]struct{ body, want string }{
		"fable unit with max": {`"tasks": [{"id": "a", "title": "A", "spec": "a", "model": "claude-fable-5-1", "effort": "max"}]`, "tasks[0].model: claude-fable-5-1 is only allowed as an approved exception"},
		"max effort":          {`"tasks": [{"id": "a", "title": "A", "spec": "a", "model": "claude-haiku-5-5", "effort": "max"}]`, `tasks[0].effort: "max" is only allowed as an approved exception`},
		"xhigh effort":        {`"tasks": [{"id": "a", "title": "A", "spec": "a", "effort": "xhigh"}]`, `tasks[0].effort: "xhigh"`},
		"fable task model":    {`"model": "claude-fable-5-1"`, "model: claude-fable-5-1 is only allowed"},
		"model not allowed":   {`"model": "claude-sonnet-5-5"`, `model: the model "claude-sonnet-5-5" is not allowed`},
		"fable resolver":      {`"conflict_resolver": {"role": "conflict_resolver", "model": "claude-fable-5-1"}`, "conflict_resolver.model: claude-fable-5-1"},
		"fable in the flow":   {`"flow": ` + fableFlow, "flow step implement model_by_complexity.high: claude-fable-5-1"},
	}
	for name, tc := range cases {
		rec := do(t, h, http.MethodPost, "/api/v1/executions", `{"repo_path": "/repo", "spec": "the plan", `+tc.body+`}`, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, name+": "+rec.Body.String())
		var body struct{ Message string }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Contains(t, body.Message, tc.want, name)
	}
	assert.Empty(t, executions.List(ctx), "no task was created")

	rec := do(t, h, http.MethodPost, "/api/v1/executions", `{"repo_path": "/repo", "spec": "the plan", "model": "claude-opus-5-5",
		"tasks": [{"id": "a", "title": "A", "spec": "a", "model": "claude-haiku-5-5", "effort": "high"}]}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// The body of a request that creates a task accepts the current names only
// and rejects what it does not know: the old names are not read over HTTP
// (they are only read from what was stored).
func TestCreateExecutionRejectsUnknownAndOldKeys(t *testing.T) {
	q := work.New(work.NewMemStore(), time.Now, time.Minute)
	executions := circuit.New(q, time.Now)
	h := server.NewHandler(server.Deps{Executions: executions, ExecutionModels: []string{"claude-opus-5-5"}, NewRequestID: func() string { return "req-1" }})
	for name, extra := range map[string]string{
		"typo":         `"bogus": 1`,
		"old units":    `"units": [{"id": "a", "title": "A", "spec": "a"}]`,
		"old idea id":  `"idea_id": "I-1"`,
		"old branch":   `"idea_branch_id": "IB-1"`,
		"old base key": `"idea_expected_base": "abc"`,
	} {
		rec := do(t, h, http.MethodPost, "/api/v1/executions", `{"repo_path": "/repo", "spec": "the plan", `+extra+`}`, nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code, name+": "+rec.Body.String())
	}
	assert.Empty(t, executions.List(context.Background()), "nothing was created")
}
