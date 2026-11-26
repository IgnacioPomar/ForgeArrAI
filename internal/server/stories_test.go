package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/server"
	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/store/storetest"
	"dor/internal/work"
	"dor/pkg/contracts"
)

func TestStoriesArchiveReportsAndRunsAPI(t *testing.T) {
	h := spacesHandler(t)
	create := func(title string) contracts.StoryView {
		t.Helper()
		rec := do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"`+title+`","body_md":"Add a Sub function."}`, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		return decodeAs[contracts.StoryView](t, rec.Body.Bytes())
	}
	list := func(query string) []string {
		t.Helper()
		rec := do(t, h, http.MethodGet, "/api/v1/stories"+query, "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		ids := []string{}
		for _, i := range decodeAs[[]contracts.StorySummary](t, rec.Body.Bytes()) {
			ids = append(ids, i.ID)
		}
		return ids
	}
	a, b := create("a"), create("b")

	rec := do(t, h, http.MethodPost, "/api/v1/stories/"+a.ID+"/archive", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	view := decodeAs[contracts.StoryView](t, rec.Body.Bytes())
	assert.True(t, view.Archived)
	assert.Equal(t, contracts.StoryDraft, view.Status, "archiving does not change the status")

	assert.Equal(t, []string{b.ID}, list(""), "archived ideas are excluded by default")
	assert.ElementsMatch(t, []string{a.ID, b.ID}, list("?include_archived=true"))
	assert.ElementsMatch(t, []string{a.ID, b.ID}, list("?include_archived=true&status=DRAFT,DELIVERED"))
	assert.Empty(t, list("?include_archived=true&status=DELIVERED"))

	rec = do(t, h, http.MethodPost, "/api/v1/stories/"+a.ID+"/unarchive", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.False(t, decodeAs[contracts.StoryView](t, rec.Body.Bytes()).Archived)
	assert.ElementsMatch(t, []string{a.ID, b.ID}, list(""))
	rec = do(t, h, http.MethodPost, "/api/v1/stories/nope/archive", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)

	rec = do(t, h, http.MethodGet, "/api/v1/stories/"+a.ID+"/reports", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, decodeAs[[]contracts.ImplementationReportView](t, rec.Body.Bytes()))
	rec = do(t, h, http.MethodGet, "/api/v1/stories/nope/reports", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)
	rec = do(t, h, http.MethodGet, "/api/v1/reports/nope", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)

	rec = do(t, h, http.MethodGet, "/api/v1/runs?type=implementation&idea_id="+a.ID, "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, decodeAs[[]contracts.RunListItem](t, rec.Body.Bytes()))
	rec = do(t, h, http.MethodGet, "/api/v1/runs?task_id=T-unknown", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, decodeAs[[]contracts.RunListItem](t, rec.Body.Bytes()))
	rec = do(t, h, http.MethodGet, "/api/v1/runs?type=galaxy", "", nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodGet, "/api/v1/runs/nope/transcript?cursor=0", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)
}

func TestArchivedStoriesAPI(t *testing.T) {
	h := spacesHandler(t)
	rec := do(t, h, http.MethodPost, "/api/v1/spaces", `{"parent_id":"`+space.PersonalID+`","type":"project","name":"Cuaderno"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	parent := decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes())
	rec = do(t, h, http.MethodPost, "/api/v1/spaces", `{"parent_id":"`+parent.ID+`","type":"service","name":"Sub"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	child := decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes())

	archive := func(spaceID, title string) string {
		t.Helper()
		rec := do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"`+title+`","body_md":"x","space_id":"`+spaceID+`"}`, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		id := decodeAs[contracts.StoryView](t, rec.Body.Bytes()).ID
		time.Sleep(2 * time.Millisecond) // distinct archived_at
		rec = do(t, h, http.MethodPost, "/api/v1/stories/"+id+"/archive", "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return id
	}
	first, second, third := archive(parent.ID, "a"), archive(parent.ID, "b"), archive(parent.ID, "c")
	sub := archive(child.ID, "d")
	page := func(query string) ([]string, int) {
		t.Helper()
		rec := do(t, h, http.MethodGet, "/api/v1/stories/archived"+query, "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		p := decodeAs[contracts.StoryPage](t, rec.Body.Bytes())
		ids := []string{}
		for _, i := range p.Items {
			ids = append(ids, i.ID)
		}
		return ids, p.Total
	}

	ids, total := page("?space_id=" + parent.ID + "&limit=2")
	assert.Equal(t, []string{third, second}, ids)
	assert.Equal(t, 3, total)
	ids, total = page("?space_id=" + parent.ID + "&limit=2&offset=2")
	assert.Equal(t, []string{first}, ids)
	assert.Equal(t, 3, total)
	ids, total = page("?space_id=" + parent.ID + "&include_descendants=true")
	assert.Equal(t, []string{sub, third, second, first}, ids)
	assert.Equal(t, 4, total)

	rec = do(t, h, http.MethodGet, "/api/v1/stories/archived", "", nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodGet, "/api/v1/stories/archived?space_id=nope", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)
	rec = do(t, h, http.MethodGet, "/api/v1/stories/archived?space_id=01900000-0000-7000-8000-0000000000ff&include_descendants=true", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)
	rec = do(t, h, http.MethodGet, "/api/v1/stories/archived?space_id="+parent.ID+"&offset=-1", "", nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
}

func TestAnswersWithNotesStartRound(t *testing.T) {
	ctx := context.Background()
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	svc := planning.New(pool, queue, planning.Config{PlanModels: []string{"claude-opus-5-5"}}, time.Now, nil)
	caps := []string{contracts.CapabilityPlanClaude, "plan:claude/claude-opus-5-5"}
	svc.RunnerSeen(ctx, "runner-1", caps, nil)
	h := server.NewHandler(server.Deps{Planning: svc, NewRequestID: func() string { return "req-1" }})

	rec := do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"CLI","body_md":"Add a Sub function."}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	story := decodeAs[contracts.StoryView](t, rec.Body.Bytes())

	// A first plan, ready, as the runner would report it.
	_, err := svc.StartRound(ctx, story.ID, "", contracts.StartRoundRequest{})
	require.NoError(t, err)
	lease, err := queue.ClaimFor(ctx, "runner-1", caps)
	require.NoError(t, err)
	require.NotNil(t, lease)
	svc.Leased(ctx, lease)
	raw, err := json.Marshal(contracts.PlanOutput{
		Outcome: contracts.OutcomePlanned, SessionID: "s1", ModeUsed: contracts.RoundModeResume,
		Result: contracts.PlanResult{Status: contracts.PlanReady, Summary: "s", PlanMarkdown: "# Plan", Questions: []contracts.PlanQuestion{}, Assumptions: []string{}},
	})
	require.NoError(t, err)
	_, err = queue.Complete(ctx, work.ResultSubmission{WorkItemID: lease.WorkItemID, RunnerID: lease.RunnerID, Attempt: lease.Attempt, InputGitCommit: lease.InputGitCommit, IdempotencyKey: "r1", Output: raw})
	require.NoError(t, err)
	require.NoError(t, svc.ResultAccepted(ctx, lease.WorkItemID, raw))

	rec = do(t, h, http.MethodPost, "/api/v1/stories/"+story.ID+"/answers", `{"round":1,"answers":[],"notes":["Use Cobra"],"start_next_round":true}`, map[string]string{"Idempotency-Key": "k1"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	view := decodeAs[contracts.StoryView](t, rec.Body.Bytes())
	require.Len(t, view.Notes, 1)
	assert.Equal(t, "Use Cobra", view.Notes[0].Text)
	require.NotNil(t, view.Notes[0].UsedInRound)
	assert.Equal(t, 2, *view.Notes[0].UsedInRound)
	assert.Equal(t, contracts.StoryPlanning, view.Status)
	require.NotEmpty(t, view.Runs)
	assert.Equal(t, contracts.RunQueued, view.Runs[len(view.Runs)-1].Status)
}

func TestIntegrationAndMergeReportAPI(t *testing.T) {
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	svc := planning.New(pool, queue, planning.Config{}, time.Now, nil)
	h := server.NewHandler(server.Deps{Planning: svc, NewRequestID: func() string { return "req-1" }})

	rec := do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"CLI","body_md":"Add a Sub function."}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	story := decodeAs[contracts.StoryView](t, rec.Body.Bytes())

	rec = do(t, h, http.MethodGet, "/api/v1/stories/"+story.ID+"/merge-reports", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `[]`, rec.Body.String())

	for _, path := range []string{"/api/v1/merge-reports/nope", "/api/v1/merge-reports/nope?format=md",
		"/api/v1/stories/" + story.ID + "/integrations/nope"} {
		rec = do(t, h, http.MethodGet, path, "", nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
	}

	// Without task execution or a finished idea nothing is prepared.
	rec = do(t, h, http.MethodPost, "/api/v1/stories/"+story.ID+"/integration/prepare", "", nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	rec = do(t, h, http.MethodPatch, "/api/v1/executions/T-1", `{"reason":"x"}`, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, "task execution is not enabled: "+rec.Body.String())
}

func TestStepAttemptTranscriptAPIRefusesUnknownAttempts(t *testing.T) {
	h := spacesHandler(t)
	for _, path := range []string{"/api/v1/executions/T-1/attempts/42/transcript", "/api/v1/executions/T-1/attempts/nope/transcript", "/api/v1/executions/T-1/attempts/0/transcript?cursor=0"} {
		rec := do(t, h, http.MethodGet, path, "", nil)
		assertError(t, rec, http.StatusNotFound, server.CodeNotFound)
	}
}

// The transcript of an attempt is paged by cursor and limit, carries the
// attempt in each line, holds only the lines of that attempt and is not
// readable through the id of another task.
func TestStepAttemptTranscriptAPI(t *testing.T) {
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
	_, err = pool.Exec(ctx, `INSERT INTO skill_blobs (sha256, name, content) VALUES ('p', 'p', 'p')`)
	require.NoError(t, err)
	q := db.New(pool)
	require.NoError(t, queue.Enqueue(ctx, work.WorkItem{ID: "T-1-u1-implement-r0", Kind: "agent"}))
	require.NoError(t, q.InsertRun(ctx, db.InsertRunParams{
		ID: "R-1", StoryID: "I-1", Kind: contracts.KindImplementation, WorkItemID: "T-1-u1-implement-r0", Status: contracts.RunRunning,
		PromptSha256: "p", SchemaSha256: "p", Input: json.RawMessage(`{}`), ExecutionID: "T-1", CreatedAt: now,
	}))
	attempt := func(lease int) int64 {
		t.Helper()
		a, err := q.InsertStepAttempt(ctx, db.InsertStepAttemptParams{
			RunID: "R-1", ExecutionID: "T-1", TaskID: "u1", StepID: "implement", WorkItemID: "T-1-u1-implement-r0", LeaseAttempt: int32(lease), StartedAt: now,
		})
		require.NoError(t, err)
		return a.ID
	}
	first, second := attempt(1), attempt(2)
	for lease, id := range map[int]int64{1: first, 2: second} {
		for seq := 1; seq <= 3; seq++ {
			require.NoError(t, q.InsertRunEvent(ctx, db.InsertRunEventParams{
				RunID: "R-1", WorkItemID: "T-1-u1-implement-r0", Attempt: int32(lease), Seq: int32(seq), Ts: now, Stream: "claude",
				Line: "attempt " + string(rune('0'+lease)) + " line " + string(rune('0'+seq)), StepAttemptID: &id,
			}))
		}
	}
	read := func(execution string, id int64, query string) *httptest.ResponseRecorder {
		return do(t, h, http.MethodGet, "/api/v1/executions/"+execution+"/attempts/"+strconv.FormatInt(id, 10)+"/transcript"+query, "", nil)
	}

	rec := read("T-1", second, "?cursor=0&limit=2")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	page := decodeAs[contracts.RunEventsPage](t, rec.Body.Bytes())
	require.Len(t, page.Events, 2)
	assert.Equal(t, "attempt 2 line 1", page.Events[0].Line)
	assert.Equal(t, "attempt 2 line 2", page.Events[1].Line)
	for _, ev := range page.Events {
		assert.Equal(t, second, ev.StepAttemptID)
		assert.Equal(t, "T-1-u1-implement-r0", ev.WorkItemID)
	}
	assert.Equal(t, page.Events[1].ID, page.Next)
	assert.False(t, page.Done, "the attempt is open and the run is running")

	rec = read("T-1", second, "?cursor="+strconv.FormatInt(page.Next, 10)+"&limit=2")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	page = decodeAs[contracts.RunEventsPage](t, rec.Body.Bytes())
	require.Len(t, page.Events, 1)
	assert.Equal(t, "attempt 2 line 3", page.Events[0].Line)

	// Close the first attempt: its page is complete.
	_, err = pool.Exec(ctx, `UPDATE step_attempts SET ended_at = now() WHERE id = $1`, first)
	require.NoError(t, err)
	rec = read("T-1", first, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	page = decodeAs[contracts.RunEventsPage](t, rec.Body.Bytes())
	require.Len(t, page.Events, 3)
	assert.Equal(t, "attempt 1 line 1", page.Events[0].Line)
	assert.True(t, page.Done)

	assertError(t, read("T-2", first, ""), http.StatusNotFound, server.CodeNotFound)
}

// The progress of an idea is served by the idea; one that does not exist is
// a 404, and an idea that never ran has no tasks, a list and not null.
func TestStoryProgressAPI(t *testing.T) {
	h := spacesHandler(t)
	rec := do(t, h, http.MethodGet, "/api/v1/stories/I-nope/progress", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)

	rec = do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"CLI","body_md":"Add a Sub function."}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	story := decodeAs[contracts.StoryView](t, rec.Body.Bytes())
	rec = do(t, h, http.MethodGet, "/api/v1/stories/"+story.ID+"/progress", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	p := decodeAs[contracts.StoryProgressView](t, rec.Body.Bytes())
	assert.Equal(t, story.ID, p.StoryID)
	assert.False(t, p.HasExecutions)
	assert.JSONEq(t, `[]`, string(mustField(t, rec.Body.Bytes(), "tasks")))
}

func mustField(t *testing.T, body []byte, name string) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &m))
	return m[name]
}
