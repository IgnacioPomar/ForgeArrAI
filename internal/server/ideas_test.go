package server_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/server"
	"dor/pkg/contracts"
)

func TestIdeasArchiveReportsAndRunsAPI(t *testing.T) {
	h := spacesHandler(t)
	create := func(title string) contracts.IdeaView {
		t.Helper()
		rec := do(t, h, http.MethodPost, "/api/v1/ideas", `{"title":"`+title+`","body_md":"Add a Sub function."}`, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		return decodeAs[contracts.IdeaView](t, rec.Body.Bytes())
	}
	list := func(query string) []string {
		t.Helper()
		rec := do(t, h, http.MethodGet, "/api/v1/ideas"+query, "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		ids := []string{}
		for _, i := range decodeAs[[]contracts.IdeaSummary](t, rec.Body.Bytes()) {
			ids = append(ids, i.ID)
		}
		return ids
	}
	a, b := create("a"), create("b")

	rec := do(t, h, http.MethodPost, "/api/v1/ideas/"+a.ID+"/archive", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	view := decodeAs[contracts.IdeaView](t, rec.Body.Bytes())
	assert.True(t, view.Archived)
	assert.Equal(t, contracts.IdeaDraft, view.Status, "archiving does not change the status")

	assert.Equal(t, []string{b.ID}, list(""), "archived ideas are excluded by default")
	assert.ElementsMatch(t, []string{a.ID, b.ID}, list("?include_archived=true"))
	assert.ElementsMatch(t, []string{a.ID, b.ID}, list("?include_archived=true&status=DRAFT,DELIVERED"))
	assert.Empty(t, list("?include_archived=true&status=DELIVERED"))

	rec = do(t, h, http.MethodPost, "/api/v1/ideas/"+a.ID+"/unarchive", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.False(t, decodeAs[contracts.IdeaView](t, rec.Body.Bytes()).Archived)
	assert.ElementsMatch(t, []string{a.ID, b.ID}, list(""))
	rec = do(t, h, http.MethodPost, "/api/v1/ideas/nope/archive", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)

	rec = do(t, h, http.MethodGet, "/api/v1/ideas/"+a.ID+"/reports", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, decodeAs[[]contracts.ImplementationReportView](t, rec.Body.Bytes()))
	rec = do(t, h, http.MethodGet, "/api/v1/ideas/nope/reports", "", nil)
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
