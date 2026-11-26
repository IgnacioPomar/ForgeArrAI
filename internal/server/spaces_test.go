package server_test

import (
	"encoding/json"
	"fmt"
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
	"dor/pkg/contracts"
)

func spacesHandler(t *testing.T) http.Handler {
	pool := storetest.New(t)
	queue := work.New(store.NewWorkStore(pool), time.Now, time.Minute)
	return server.NewHandler(server.Deps{
		Spaces:       space.New(pool, time.Now, nil),
		Planning:     planning.New(pool, queue, planning.Config{}, time.Now, nil),
		NewRequestID: func() string { return "req-1" },
	})
}

func decodeAs[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(body, &v), string(body))
	return v
}

func TestSpaceTypesMetaWithoutDatabase(t *testing.T) {
	h := server.NewHandler(server.Deps{})
	rec := do(t, h, http.MethodGet, "/api/v1/meta/space-types", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	meta := decodeAs[contracts.SpaceTypesMeta](t, rec.Body.Bytes())
	assert.Len(t, meta.Types, 15)
	assert.Contains(t, meta.RepositoryRoles, "source")

	rec = do(t, h, http.MethodGet, "/api/v1/spaces", "", nil)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

func TestSpacesAPI(t *testing.T) {
	h := spacesHandler(t)
	create := func(parent, typ, name string) contracts.SpaceDetail {
		t.Helper()
		body := fmt.Sprintf(`{"parent_id":%q,"type":%q,"name":%q}`, parent, typ, name)
		if parent == "" {
			body = fmt.Sprintf(`{"type":%q,"name":%q}`, typ, name)
		}
		rec := do(t, h, http.MethodPost, "/api/v1/spaces", body, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		return decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes())
	}

	company := create(space.PersonalID, "company", "Empresa X")
	product := create(company.ID, "product", "Plataforma")
	api := create(product.ID, "service", "api")
	sdk := create(product.ID, "library", "sdk")
	assert.Empty(t, sdk.Warnings)
	assert.Equal(t, []string{"Personal", "Empresa X", "Plataforma"}, refNames(sdk.Ancestors))

	// Duplicates and bad input.
	rec := do(t, h, http.MethodPost, "/api/v1/spaces", `{"parent_id":"`+product.ID+`","type":"service","name":"API"}`, nil)
	assertError(t, rec, http.StatusConflict, server.CodeConflict)
	rec = do(t, h, http.MethodPost, "/api/v1/spaces", `{"type":"galaxy","name":"x"}`, nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodPost, "/api/v1/spaces", `{"type":"project","name":"x","unknown":1}`, nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodGet, "/api/v1/spaces/nope", "", nil)
	assertError(t, rec, http.StatusNotFound, server.CodeNotFound)

	// Repositories: source, docs and specs on api; credentials rejected.
	for _, r := range []string{
		`{"role":"source","url":"https://git.example.com/api.git"}`,
		`{"role":"docs","url":"https://git.example.com/docs.git"}`,
		`{"role":"specs","url":"git@git.example.com:specs.git","default_branch":"trunk"}`,
	} {
		rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+api.ID+"/repositories", r, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		assert.True(t, decodeAs[contracts.SpaceRepositoryView](t, rec.Body.Bytes()).IsPrimary)
	}
	rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+api.ID+"/repositories", `{"role":"source","url":"https://u:p@git.example.com/x.git"}`, nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodGet, "/api/v1/spaces/"+api.ID+"/repositories", "", nil)
	repos := decodeAs[[]contracts.SpaceRepositoryView](t, rec.Body.Bytes())
	require.Len(t, repos, 3)
	rec = do(t, h, http.MethodPatch, "/api/v1/spaces/"+api.ID+"/repositories/"+repos[0].ID, `{"label":"principal"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "principal", decodeAs[contracts.SpaceRepositoryView](t, rec.Body.Bytes()).Label)

	// sdk has no source of its own.
	rec = do(t, h, http.MethodGet, "/api/v1/spaces/"+sdk.ID, "", nil)
	assert.False(t, decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes()).HasPrimarySource)
	rec = do(t, h, http.MethodGet, "/api/v1/spaces/"+api.ID, "", nil)
	assert.True(t, decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes()).HasPrimarySource)

	// Tags.
	rec = do(t, h, http.MethodPost, "/api/v1/tags", `{"name":"Go"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code)
	tag := decodeAs[contracts.TagView](t, rec.Body.Bytes())
	rec = do(t, h, http.MethodPut, "/api/v1/spaces/"+sdk.ID+"/tags/"+tag.ID, "", nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec = do(t, h, http.MethodGet, "/api/v1/tags?q=g", "", nil)
	assert.Len(t, decodeAs[[]contracts.TagView](t, rec.Body.Bytes()), 1)

	// Filters, one level and with descendants.
	list := func(query string) []string {
		t.Helper()
		rec := do(t, h, http.MethodGet, "/api/v1/spaces?"+query, "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		names := []string{}
		for _, v := range decodeAs[[]contracts.SpaceView](t, rec.Body.Bytes()) {
			names = append(names, v.Name)
		}
		return names
	}
	assert.Equal(t, []string{"Personal"}, list(""))
	assert.Equal(t, []string{"api", "sdk"}, list("parent_id="+product.ID))
	assert.Empty(t, list("parent_id="+company.ID+"&type=library"))
	assert.Equal(t, []string{"sdk"}, list("parent_id="+company.ID+"&type=library&include_descendants=true"))
	assert.Equal(t, []string{"sdk"}, list("tag=go&include_descendants=true"))
	assert.Equal(t, []string{"Personal"}, list("tag=go&tree=true"))

	// Move between branches: warnings, never a refusal.
	other := create(space.PersonalID, "company", "Empresa Y")
	rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+api.ID+"/move", `{"parent_id":"`+other.ID+`"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	moved := decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes())
	assert.Len(t, moved.Warnings, 1, "a service does not usually go in a company")
	assert.Equal(t, other.ID, *moved.ParentID)
	rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+company.ID+"/move", `{"parent_id":"`+sdk.ID+`"}`, nil)
	assertError(t, rec, http.StatusBadRequest, server.CodeInvalidRequest)
	rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+other.ID+"/move", `{"parent_id":null}`, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Nil(t, decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes()).ParentID)

	// Ideas by notebook, with and without the notebooks below.
	rec = do(t, h, http.MethodPost, "/api/v1/stories", `{"body_md":"Roadmap de sdk","space_id":"`+sdk.ID+`"}`, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	stories := func(query string) int {
		rec := do(t, h, http.MethodGet, "/api/v1/stories?"+query, "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return len(decodeAs[[]contracts.StorySummary](t, rec.Body.Bytes()))
	}
	assert.Equal(t, 1, stories("space_id="+sdk.ID))
	assert.Equal(t, 0, stories("space_id="+company.ID))
	assert.Equal(t, 1, stories("space_id="+company.ID+"&include_descendants=true"))
	assert.Equal(t, 0, stories("space_id="+other.ID+"&include_descendants=true"))

	// Archive with and without cascade; delete only empty notebooks.
	rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+company.ID+"/archive", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"Plataforma"}, list("parent_id="+company.ID+"&status=active"))
	rec = do(t, h, http.MethodPost, "/api/v1/spaces/"+company.ID+"/archive", `{"cascade":true}`, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"Plataforma", "sdk"}, list("parent_id="+company.ID+"&status=archived&include_descendants=true"))
	rec = do(t, h, http.MethodDelete, "/api/v1/spaces/"+sdk.ID, "", nil)
	assertError(t, rec, http.StatusConflict, server.CodeConflict)
	rec = do(t, h, http.MethodDelete, "/api/v1/spaces/"+api.ID, "", nil)
	assert.Equal(t, http.StatusNoContent, rec.Code, "repositories go with the notebook")
	rec = do(t, h, http.MethodPatch, "/api/v1/spaces/"+other.ID, `{"name":"Empresa Z","color":"#123456"}`, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "empresa-y", decodeAs[contracts.SpaceDetail](t, rec.Body.Bytes()).Slug, "the slug only changes when asked")
}

func refNames(refs []contracts.SpaceRef) []string {
	out := []string{}
	for _, r := range refs {
		out = append(out, r.Name)
	}
	return out
}
