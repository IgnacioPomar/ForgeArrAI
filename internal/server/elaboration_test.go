package server_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/planning"
	"dor/internal/server"
	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/store/storetest"
	"dor/internal/work"
	"dor/internal/workflows"
	"dor/pkg/contracts"
)

func elaborationHandler(t *testing.T) http.Handler {
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	svc := planning.New(pool, queue, planning.Config{PlanModels: []string{"claude-opus-5-5"}}, time.Now, nil)
	svc.RunnerSeen(context.Background(), "runner-1", []string{"elaborate:claude/claude-opus-5-5"}, nil)
	return server.NewHandler(server.Deps{
		Spaces:       space.New(pool, time.Now, nil),
		Planning:     svc,
		Flows:        workflows.New(pool, nil, time.Now, nil),
		NewRequestID: func() string { return "req-1" },
	})
}

func TestElaborationChatAPI(t *testing.T) {
	h := elaborationHandler(t)
	rec := do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"CLI","body_md":"Add a Sub function."}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	story := decodeAs[contracts.StoryView](t, rec.Body.Bytes())
	base := "/api/v1/stories/" + story.ID + "/chat"

	assertError(t, do(t, h, http.MethodGet, base, "", nil), http.StatusNotFound, server.CodeNotFound)
	assertError(t, do(t, h, http.MethodGet, "/api/v1/stories/nope/chat", "", nil), http.StatusNotFound, server.CodeNotFound)

	rec = do(t, h, http.MethodPost, base, "", nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	chat := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	assert.Equal(t, "claude", chat.Tool)
	assert.Equal(t, contracts.ElaborationPromptKey, chat.Prompt.Key)
	assertError(t, do(t, h, http.MethodPost, base, "", nil), http.StatusConflict, server.CodeConflict)

	rec = do(t, h, http.MethodGet, base, "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, chat.ID, decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).ID)

	// A model nobody serves, and a body that does not decode.
	assertError(t, do(t, h, http.MethodPost, base+"/messages", `{"content_md":"hi","model":"gpt-nope","tool":"codex"}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	assertError(t, do(t, h, http.MethodPost, base+"/messages", `{"nope":`, nil), http.StatusBadRequest, server.CodeInvalidRequest)

	rec = do(t, h, http.MethodPost, base+"/messages", `{"content_md":"Also subtraction"}`, map[string]string{"Idempotency-Key": "k1"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	chat = decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	require.Len(t, chat.Messages, 2)
	assert.True(t, chat.Busy)
	answer := chat.Messages[1]
	assertError(t, do(t, h, http.MethodPost, base+"/messages", `{"content_md":"again"}`, map[string]string{"Idempotency-Key": "k2"}), http.StatusConflict, server.CodeConflict)

	rec = do(t, h, http.MethodPost, base+"/messages/"+answer.ID+"/cancel", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).Busy)
	rec = do(t, h, http.MethodPost, base+"/messages/"+answer.ID+"/retry", "", map[string]string{"Idempotency-Key": "k3"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	chat = decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	require.True(t, chat.Busy)
	answer = chat.Messages[len(chat.Messages)-1]
	assertError(t, do(t, h, http.MethodPost, base+"/messages/nope/cancel", "", nil), http.StatusNotFound, server.CodeNotFound)

	// Prompt: exactly one change at a time; an override and its removal.
	assertError(t, do(t, h, http.MethodPut, base+"/prompt", `{}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodPost, base+"/messages/"+answer.ID+"/cancel", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = do(t, h, http.MethodPut, base+"/prompt", `{"override_md":"Be brief."}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	pv := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).Prompt
	assert.True(t, pv.Overridden)
	assert.Equal(t, "Be brief.", pv.Content)
	rec = do(t, h, http.MethodPut, base+"/prompt", `{"clear_override":true}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).Prompt.Overridden)

	// Drafts: save, apply as a new version; the story never starts a plan.
	rec = do(t, h, http.MethodPost, base+"/drafts", `{"content_md":"Add Sub and a CLI."}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	chat = decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	require.NotNil(t, chat.Draft)
	assertError(t, do(t, h, http.MethodPost, base+"/drafts/nope/apply", "", nil), http.StatusNotFound, server.CodeNotFound)
	rec = do(t, h, http.MethodPost, base+"/drafts/"+chat.Draft.ID+"/apply", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	view := decodeAs[contracts.StoryView](t, rec.Body.Bytes())
	assert.Equal(t, 2, view.CurrentVersion)
	assert.Equal(t, contracts.StoryDraft, view.Status)
}

func TestSpaceElaborationPromptAPI(t *testing.T) {
	h := elaborationHandler(t)
	rec := do(t, h, http.MethodPost, "/api/v1/spaces", `{"type":"product","name":"Nb"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	sp := decodeAs[contracts.SpaceView](t, rec.Body.Bytes())
	path := "/api/v1/spaces/" + sp.ID + "/elaboration-prompt"

	rec = do(t, h, http.MethodGet, path, "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	v := decodeAs[contracts.SpaceElaborationPromptView](t, rec.Body.Bytes())
	assert.Nil(t, v.Key)
	assert.Equal(t, contracts.ElaborationPromptKey, v.Effective.Key)

	rec = do(t, h, http.MethodPut, path, `{"key":"idea-elaboration"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	v = decodeAs[contracts.SpaceElaborationPromptView](t, rec.Body.Bytes())
	require.NotNil(t, v.Key)
	assert.Equal(t, "idea-elaboration", *v.Key)
	assertError(t, do(t, h, http.MethodPut, path, `{"key":"nope"}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodPut, path, `{"key":null}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Nil(t, decodeAs[contracts.SpaceElaborationPromptView](t, rec.Body.Bytes()).Key)
	assertError(t, do(t, h, http.MethodGet, "/api/v1/spaces/nope/elaboration-prompt", "", nil), http.StatusNotFound, server.CodeNotFound)
	assertError(t, do(t, h, http.MethodPut, "/api/v1/spaces/nope/elaboration-prompt", `{"key":null}`, nil), http.StatusNotFound, server.CodeNotFound)

	// A body without "key" is not a request to clear it.
	rec = do(t, h, http.MethodPut, path, `{"key":"idea-elaboration"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertError(t, do(t, h, http.MethodPut, path, `{}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodGet, path, "", nil)
	require.NotNil(t, decodeAs[contracts.SpaceElaborationPromptView](t, rec.Body.Bytes()).Key)

	// A child notebook inherits it.
	rec = do(t, h, http.MethodPost, "/api/v1/spaces", `{"parent_id":"`+sp.ID+`","type":"service","name":"Child"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	child := decodeAs[contracts.SpaceView](t, rec.Body.Bytes())
	rec = do(t, h, http.MethodGet, "/api/v1/spaces/"+child.ID+"/elaboration-prompt", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	cv := decodeAs[contracts.SpaceElaborationPromptView](t, rec.Body.Bytes())
	assert.Nil(t, cv.Key)
	assert.Equal(t, contracts.ElaborationPromptSpace, cv.Effective.Source)
	assert.Equal(t, sp.ID, cv.Effective.SourceSpaceID)
}

func TestElaborationChatAPIErrorsAndReplay(t *testing.T) {
	ctx := context.Background()
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	svc := planning.New(pool, queue, planning.Config{PlanModels: []string{"claude-opus-5-5"}}, time.Now, nil)
	svc.RunnerSeen(ctx, "runner-1", []string{"elaborate:claude/claude-opus-5-5", contracts.CapabilityPlanClaude, "plan:claude/claude-opus-5-5"}, nil)
	h := server.NewHandler(server.Deps{Planning: svc, NewRequestID: func() string { return "req-1" }})
	newStory := func() (string, string) {
		rec := do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"CLI","body_md":"Add a Sub function."}`, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		id := decodeAs[contracts.StoryView](t, rec.Body.Bytes()).ID
		rec = do(t, h, http.MethodPost, "/api/v1/stories/"+id+"/chat", "", nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		return id, "/api/v1/stories/" + id + "/chat"
	}
	id, base := newStory()

	// Replaying a request with the same key changes nothing.
	hdr := map[string]string{"Idempotency-Key": "same"}
	rec := do(t, h, http.MethodPost, base+"/messages", `{"content_md":"Also subtraction"}`, hdr)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	first := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	rec = do(t, h, http.MethodPost, base+"/messages", `{"content_md":"Also subtraction"}`, hdr)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	again := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	assert.Len(t, again.Messages, 2)
	assert.Equal(t, first.Messages[1].ID, again.Messages[1].ID)
	assert.Equal(t, first.Messages[1].RunID, again.Messages[1].RunID)
	// A plan round cannot start while a turn runs.
	assertError(t, do(t, h, http.MethodPost, "/api/v1/stories/"+id+"/rounds", `{}`, map[string]string{"Idempotency-Key": "r"}), http.StatusConflict, server.CodeConflict)
	failed := first.Messages[1]
	rec = do(t, h, http.MethodPost, base+"/messages/"+failed.ID+"/cancel", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	hdr = map[string]string{"Idempotency-Key": "retry"}
	rec = do(t, h, http.MethodPost, base+"/messages/"+failed.ID+"/retry", "", hdr)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	r1 := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	rec = do(t, h, http.MethodPost, base+"/messages/"+failed.ID+"/retry", "", hdr)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	r2 := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	assert.Equal(t, len(r1.Messages), len(r2.Messages))
	assert.Equal(t, r1.Messages[len(r1.Messages)-1].RunID, r2.Messages[len(r2.Messages)-1].RunID)

	rec = do(t, h, http.MethodPost, base+"/messages/"+r2.Messages[len(r2.Messages)-1].ID+"/cancel", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Bad input.
	assertError(t, do(t, h, http.MethodPost, base+"/messages/nope/retry", "", map[string]string{"Idempotency-Key": "x"}), http.StatusNotFound, server.CodeNotFound)
	assertError(t, do(t, h, http.MethodPost, base+"/messages", `{"content_md":"  "}`, map[string]string{"Idempotency-Key": "e"}), http.StatusBadRequest, server.CodeInvalidRequest)
	assertError(t, do(t, h, http.MethodPost, base+"/messages", `{"content_md":"x","bogus":1}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	assertError(t, do(t, h, http.MethodPut, base+"/prompt", `{"override_md":"a","clear_override":true}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)

	// A draft of another conversation is not found.
	_, otherBase := newStory()
	_, idleBase := newStory()
	rec = do(t, h, http.MethodPost, otherBase+"/drafts", `{"content_md":"Other text"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	foreign := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).Draft
	require.NotNil(t, foreign)
	assertError(t, do(t, h, http.MethodPost, idleBase+"/drafts/"+foreign.ID+"/apply", "", nil), http.StatusNotFound, server.CodeNotFound)

	// A running plan blocks a turn.
	pid, pbase := newStory()
	rec = do(t, h, http.MethodPost, "/api/v1/stories/"+pid+"/rounds", `{}`, map[string]string{"Idempotency-Key": "p"})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assertError(t, do(t, h, http.MethodPost, pbase+"/messages", `{"content_md":"hi"}`, map[string]string{"Idempotency-Key": "m"}), http.StatusConflict, server.CodeConflict)

	// A closed story is read-only.
	cid, cbase := newStory()
	rec = do(t, h, http.MethodPost, cbase+"/drafts", `{"content_md":"Closed text"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	draft := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).Draft
	require.Equal(t, http.StatusOK, do(t, h, http.MethodPost, "/api/v1/stories/"+cid+"/cancel", "", nil).Code)
	assertError(t, do(t, h, http.MethodPost, cbase+"/messages", `{"content_md":"hi"}`, map[string]string{"Idempotency-Key": "c"}), http.StatusConflict, server.CodeConflict)
	assertError(t, do(t, h, http.MethodPost, cbase+"/drafts/"+draft.ID+"/apply", "", nil), http.StatusConflict, server.CodeConflict)
	rec = do(t, h, http.MethodGet, cbase, "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).ReadOnly)
}

func TestChatSkillKeyAPI(t *testing.T) {
	h := elaborationHandler(t)
	rec := do(t, h, http.MethodPost, "/api/v1/stories", `{"title":"CLI","body_md":"Add a Sub function."}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	story := decodeAs[contracts.StoryView](t, rec.Body.Bytes())
	base := "/api/v1/stories/" + story.ID + "/chat"

	rec = do(t, h, http.MethodPost, "/api/v1/skills", `{"key":"draft-only","name":"x","role":"elaborator","content":"x"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assertError(t, do(t, h, http.MethodPost, base, `{"skill_key":"nope"}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	assertError(t, do(t, h, http.MethodPost, base, `{"skill_key":"draft-only"}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)

	rec = do(t, h, http.MethodPost, base, `{"skill_key":"idea-elaboration"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	chat := decodeAs[contracts.StoryChatView](t, rec.Body.Bytes())
	assert.Equal(t, "idea-elaboration", chat.Prompt.Key)

	// Another role or unpublished: 400. Combined with another option: 400.
	assertError(t, do(t, h, http.MethodPut, base+"/prompt", `{"skill_key":"draft-only"}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	assertError(t, do(t, h, http.MethodPut, base+"/prompt", `{"skill_key":"idea-elaboration","clear_override":true}`, nil), http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodPut, base+"/prompt", `{"skill_key":"idea-elaboration"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "idea-elaboration", decodeAs[contracts.StoryChatView](t, rec.Body.Bytes()).Prompt.Key)
}
