package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/server"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/store/storetest"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func f64p(v float64) *float64 { return &v }
func i64ptr(v int64) *int64   { return &v }

// The trace of an idea and of a task, the filters, the template by hash and
// the 404 of what does not exist.
func TestTraceAPI(t *testing.T) {
	ctx := context.Background()
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	h := server.NewHandler(server.Deps{
		Planning:     planning.New(pool, queue, planning.Config{}, time.Now, nil),
		NewRequestID: func() string { return "req-1" },
	})
	now := time.Now().UTC()
	_, err := pool.Exec(ctx, `INSERT INTO stories (id, title, status, model, round_mode, max_rounds, space_id)
		VALUES ('I-1', 't', 'IMPLEMENTING', 'm', 'resume', 3, '01900000-0000-7000-8000-000000000001')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO skill_blobs (sha256, name, content) VALUES ('p', 'implementer@1', 'Implementa {{.Spec}}')`)
	require.NoError(t, err)
	q := db.New(pool)
	runID := "R-1"
	require.NoError(t, queue.Enqueue(ctx, work.WorkItem{ID: "T-1-u1-implement-r0", Kind: "agent"}))
	require.NoError(t, q.InsertRun(ctx, db.InsertRunParams{
		ID: "R-1", StoryID: "I-1", Kind: contracts.KindImplementation, WorkItemID: "T-1-u1-implement-r0", Status: contracts.RunRunning,
		PromptSha256: "p", SchemaSha256: "p", Input: json.RawMessage(`{}`), ExecutionID: "T-1", CreatedAt: now,
	}))
	a, err := q.InsertStepAttempt(ctx, db.InsertStepAttemptParams{
		RunID: "R-1", ExecutionID: "T-1", TaskID: "u1", StepID: "implement", WorkItemID: "T-1-u1-implement-r0", LeaseAttempt: 1, StartedAt: now,
	})
	require.NoError(t, err)
	story, p := "I-1", "p"
	require.NoError(t, q.InsertLLMCall(ctx, db.InsertLLMCallParams{
		StoryID: &story, ExecutionID: "T-1", RunID: &runID, StepAttemptID: &a.ID, WorkItemID: "T-1-u1-implement-r0", LeaseAttempt: 1,
		Phase: "implementation", Role: "executor", StepID: "implement", TaskID: "u1", Status: "succeeded", CostUsd: f64p(0.5),
		InputTokens: i64ptr(10), OutputTokens: i64ptr(5), EstInputTokens: i64ptr(12), EstOutputTokens: i64ptr(6), EstMethod: "chars4-v1",
		PromptSha256: &p, StartedAt: now, CreatedAt: now,
	}))

	rec := do(t, h, http.MethodGet, "/api/v1/stories/I-1/trace", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	v := decodeAs[contracts.StoryTraceView](t, rec.Body.Bytes())
	assert.Equal(t, "I-1", v.StoryID)
	assert.Equal(t, 1, v.Totals.Calls)
	assert.InDelta(t, 0.5, v.Totals.CostUSD, 1e-9)
	assert.EqualValues(t, 10, v.Totals.Tokens.Input)
	assert.EqualValues(t, 12, v.Totals.Tokens.EstInput)
	require.Len(t, v.Calls, 1)
	assert.Equal(t, "/api/v1/executions/T-1/attempts/"+strconv.FormatInt(a.ID, 10)+"/transcript", v.Calls[0].Links.Transcript)
	assert.Equal(t, "/api/v1/skill-blobs/p", v.Calls[0].Links.Prompt)
	assert.JSONEq(t, `[]`, string(mustField(t, rec.Body.Bytes(), "commands")))
	assert.JSONEq(t, `{"count":0}`, string(mustField(t, rec.Body.Bytes(), "pending_summary")))
	assert.Equal(t, contracts.TraceKindCall, v.Calls[0].Kind)
	assert.False(t, v.Calls[0].ReadOnly)
	assert.JSONEq(t, `[]`, string(mustField(t, rec.Body.Bytes(), "untracked")))

	for query, want := range map[string]int{"?role=executor": 1, "?role=adversary": 0, "?phase=plan": 0, "?task_id=T-1": 1, "?task_id=T-2": 0, "?pending=true": 0, "?pending=false": 1} {
		rec = do(t, h, http.MethodGet, "/api/v1/stories/I-1/trace"+query, "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Len(t, decodeAs[contracts.StoryTraceView](t, rec.Body.Bytes()).Calls, want, query)
	}

	rec = do(t, h, http.MethodGet, "/api/v1/executions/T-1/trace", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	tv := decodeAs[contracts.ExecutionTraceView](t, rec.Body.Bytes())
	assert.Equal(t, "T-1", tv.ExecutionID)
	assert.Equal(t, "I-1", tv.StoryID)
	assert.Equal(t, 1, tv.Totals.Calls)
	require.NotNil(t, tv.Plan)

	rec = do(t, h, http.MethodGet, "/api/v1/skill-blobs/p", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	blob := decodeAs[contracts.PromptBlobView](t, rec.Body.Bytes())
	assert.Equal(t, contracts.PromptBlobView{SHA256: "p", Name: "implementer@1", Content: "Implementa {{.Spec}}"}, blob)

	for _, path := range []string{"/api/v1/stories/I-nope/trace", "/api/v1/executions/T-nope/trace", "/api/v1/skill-blobs/nope"} {
		assertError(t, do(t, h, http.MethodGet, path, "", nil), http.StatusNotFound, server.CodeNotFound)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/stories/I-1/trace", "", nil)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "the trace is read-only")
}
