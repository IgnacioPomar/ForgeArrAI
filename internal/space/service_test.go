package space_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"dor/internal/space"
	"dor/internal/store/storetest"
	"dor/pkg/contracts"
)

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	svc  *space.Service
	logs *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func setup(t *testing.T) *env {
	pool := storetest.New(t)
	logs := &syncBuffer{}
	return &env{t: t, ctx: context.Background(), pool: pool, logs: logs,
		svc: space.New(pool, time.Now, slog.New(slog.NewTextHandler(logs, nil)))}
}

func (e *env) create(parent *string, typ, name string) contracts.SpaceDetail {
	e.t.Helper()
	d, err := e.svc.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: parent, Type: typ, Name: name})
	require.NoError(e.t, err)
	return d
}

func ptr(s string) *string { return &s }

func personal() *string { return ptr(space.PersonalID) }

func TestSeededPersonalRoot(t *testing.T) {
	e := setup(t)
	roots, err := e.svc.List(e.ctx, space.Filter{})
	require.NoError(t, err)
	require.Len(t, roots, 1)
	assert.Equal(t, space.PersonalID, roots[0].ID)
	assert.Equal(t, "personal", roots[0].Type)
	assert.Equal(t, "Personal", roots[0].Name)
}

func TestCRUD(t *testing.T) {
	e := setup(t)
	company := e.create(personal(), "company", "Empresa X")
	assert.Empty(t, company.Warnings)
	assert.Equal(t, "empresa-x", company.Slug)
	assert.Equal(t, contracts.SpaceActive, company.Status)
	assert.Equal(t, []contracts.SpaceRef{{ID: space.PersonalID, Type: "personal", Name: "Personal", Slug: "personal"}}, company.Ancestors)

	name, desc := "Empresa Y", "La de siempre"
	up, err := e.svc.Update(e.ctx, company.ID, contracts.UpdateSpaceRequest{Name: &name, Description: &desc, Slug: ptr("")})
	require.NoError(t, err)
	assert.Equal(t, "Empresa Y", up.Name)
	assert.Equal(t, "empresa-y", up.Slug)
	assert.Equal(t, desc, up.Description)

	got, err := e.svc.Get(e.ctx, company.ID)
	require.NoError(t, err)
	assert.Equal(t, up.SpaceView, got.SpaceView)

	p, err := e.svc.Get(e.ctx, space.PersonalID)
	require.NoError(t, err)
	assert.Equal(t, 1, p.ChildCount)
	require.Len(t, p.Children, 1)

	require.NoError(t, e.svc.Delete(e.ctx, company.ID))
	_, err = e.svc.Get(e.ctx, company.ID)
	assert.ErrorIs(t, err, space.ErrNotFound)
	_, err = e.svc.Get(e.ctx, "not-a-uuid")
	assert.ErrorIs(t, err, space.ErrNotFound)

	_, err = e.svc.Create(e.ctx, contracts.CreateSpaceRequest{Type: "galaxy", Name: "x"})
	assert.ErrorIs(t, err, space.ErrInvalid)
	_, err = e.svc.Create(e.ctx, contracts.CreateSpaceRequest{Type: "project", Name: " "})
	assert.ErrorIs(t, err, space.ErrInvalid)
	_, err = e.svc.Create(e.ctx, contracts.CreateSpaceRequest{Type: "project", Name: "x", ParentID: ptr("01900000-0000-7000-8000-0000000000ff")})
	assert.ErrorIs(t, err, space.ErrInvalid)
}

func TestDeleteOnlyWithoutChildrenNorWork(t *testing.T) {
	e := setup(t)
	parent := e.create(personal(), "company", "Empresa")
	child := e.create(&parent.ID, "product", "Plataforma")
	assert.ErrorIs(t, e.svc.Delete(e.ctx, parent.ID), space.ErrConflict)

	_, err := e.pool.Exec(e.ctx, `INSERT INTO stories (id, title, status, model, round_mode, max_rounds, space_id)
		VALUES ('I-1', 'idea', 'DRAFT', 'm', 'resume', 3, $1)`, child.ID)
	require.NoError(t, err)
	assert.ErrorIs(t, e.svc.Delete(e.ctx, child.ID), space.ErrConflict)
}

func TestSiblingNamesAreUniqueCaseInsensitive(t *testing.T) {
	e := setup(t)
	e.create(personal(), "project", "Alpha")
	_, err := e.svc.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: personal(), Type: "project", Name: "ALPHA"})
	assert.ErrorIs(t, err, space.ErrConflict)
	// Same name at another level is fine.
	other := e.create(personal(), "company", "Beta")
	e.create(&other.ID, "project", "alpha")

	// Roots are siblings of each other.
	e.create(nil, "company", "Raíz")
	_, err = e.svc.Create(e.ctx, contracts.CreateSpaceRequest{Type: "company", Name: "raíz"})
	assert.ErrorIs(t, err, space.ErrConflict)
	_, err = e.svc.Create(e.ctx, contracts.CreateSpaceRequest{Type: "personal", Name: "personal"})
	assert.ErrorIs(t, err, space.ErrConflict)
	// Slugs too.
	_, err = e.svc.Create(e.ctx, contracts.CreateSpaceRequest{Type: "company", Name: "Raiz"})
	assert.ErrorIs(t, err, space.ErrConflict)

	// Moving next to a sibling with the same name conflicts as well.
	_, err = e.svc.Move(e.ctx, other.ID, nil)
	require.NoError(t, err)
	dup := e.create(personal(), "company", "beta")
	_, err = e.svc.Move(e.ctx, dup.ID, nil)
	assert.ErrorIs(t, err, space.ErrConflict)
}

func TestMoveRejectsCycles(t *testing.T) {
	e := setup(t)
	a := e.create(personal(), "project", "A")
	b := e.create(&a.ID, "project", "B")
	c := e.create(&b.ID, "project", "C")

	_, err := e.svc.Move(e.ctx, a.ID, &a.ID)
	assert.ErrorIs(t, err, space.ErrInvalid)
	_, err = e.svc.Move(e.ctx, a.ID, &b.ID)
	assert.ErrorIs(t, err, space.ErrInvalid)
	_, err = e.svc.Move(e.ctx, a.ID, &c.ID)
	assert.ErrorIs(t, err, space.ErrInvalid)

	// Valid moves: C to the root and A under C.
	_, err = e.svc.Move(e.ctx, c.ID, nil)
	require.NoError(t, err)
	moved, err := e.svc.Move(e.ctx, a.ID, &c.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"C"}, refNames(moved.Ancestors))
}

func refNames(refs []contracts.SpaceRef) []string {
	out := []string{}
	for _, r := range refs {
		out = append(out, r.Name)
	}
	return out
}

func TestSuggestedParentsWarnWithoutBlocking(t *testing.T) {
	e := setup(t)
	lib := e.create(personal(), "library", "sdk")
	assert.Empty(t, lib.Warnings)

	odd, err := e.svc.Create(e.ctx, contracts.CreateSpaceRequest{ParentID: &lib.ID, Type: "company", Name: "Empresa"})
	require.NoError(t, err)
	require.Len(t, odd.Warnings, 1)
	assert.Contains(t, odd.Warnings[0], "Librería")
	assert.Equal(t, lib.ID, *odd.ParentID)

	// Moving between branches reports the new nesting.
	product := e.create(personal(), "company", "Empresa X")
	moved, err := e.svc.Move(e.ctx, lib.ID, &product.ID)
	require.NoError(t, err)
	assert.Empty(t, moved.Warnings, "a library fits in a company")
	moved, err = e.svc.Move(e.ctx, odd.ID, nil)
	require.NoError(t, err)
	assert.Empty(t, moved.Warnings, "a company fits at the root")
	svc := e.create(personal(), "service", "api")
	require.Len(t, svc.Warnings, 1)
	moved, err = e.svc.Move(e.ctx, svc.ID, nil)
	require.NoError(t, err)
	assert.Len(t, moved.Warnings, 1)

	// Changing the type is checked too.
	up, err := e.svc.Update(e.ctx, lib.ID, contracts.UpdateSpaceRequest{Type: ptr("personal")})
	require.NoError(t, err)
	assert.Len(t, up.Warnings, 1)
	assert.Equal(t, "personal", up.Type)
}

func TestDeepTree(t *testing.T) {
	e := setup(t)
	const depth = 50
	ids := []string{space.PersonalID}
	for i := 1; i <= depth; i++ {
		parent := ids[len(ids)-1]
		d := e.create(&parent, "project", fmt.Sprintf("nivel %d", i))
		require.Len(t, d.Ancestors, i)
		ids = append(ids, d.ID)
	}
	leaf := ids[len(ids)-1]
	path, err := e.svc.Ancestors(e.ctx, leaf)
	require.NoError(t, err)
	require.Len(t, path, depth+1)
	for i, r := range path {
		assert.Equal(t, ids[i], r.ID)
	}
	desc, err := e.svc.DescendantIDs(e.ctx, space.PersonalID)
	require.NoError(t, err)
	assert.Equal(t, ids, desc)

	// Move the deepest half under a new branch and back at another level.
	branch := e.create(personal(), "project", "rama")
	_, err = e.svc.Move(e.ctx, ids[25], &branch.ID)
	require.NoError(t, err)
	path, err = e.svc.Ancestors(e.ctx, leaf)
	require.NoError(t, err)
	assert.Len(t, path, depth-25+3) // Personal › rama › nivel 25 … nivel 50
	assert.Equal(t, branch.ID, path[1].ID)
	_, err = e.svc.Move(e.ctx, branch.ID, &leaf)
	assert.ErrorIs(t, err, space.ErrInvalid, "rama is now an ancestor of the leaf")
	_, err = e.svc.Move(e.ctx, ids[25], &ids[24])
	require.NoError(t, err)

	tree, err := e.svc.List(e.ctx, space.Filter{Tree: true})
	require.NoError(t, err)
	require.Len(t, tree, 1)
	n, levels := tree[0], 0
	for len(n.Children) > 0 {
		var next *contracts.SpaceView
		for i := range n.Children {
			if n.Children[i].Name != "rama" {
				next = &n.Children[i]
			}
		}
		n, levels = *next, levels+1
	}
	assert.Equal(t, depth, levels)
	assert.Equal(t, leaf, n.ID)
}

func TestCorruptCycleEndsQueriesAndIsLogged(t *testing.T) {
	e := setup(t)
	a := e.create(personal(), "project", "A")
	b := e.create(&a.ID, "project", "B")
	c := e.create(&b.ID, "project", "C")
	// Corrupt the tree by hand: A under C.
	_, err := e.pool.Exec(e.ctx, `UPDATE space SET parent_id = $1 WHERE id = $2`, c.ID, a.ID)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	path, err := e.svc.Ancestors(ctx, c.ID)
	require.NoError(t, err)
	assert.Len(t, path, 3)
	ids, err := e.svc.DescendantIDs(ctx, a.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{a.ID, b.ID, c.ID}, ids)
	_, err = e.svc.List(ctx, space.Filter{ParentID: &a.ID, Tree: true})
	require.NoError(t, err)
	_, err = e.svc.Get(ctx, b.ID)
	require.NoError(t, err)
	assert.Contains(t, e.logs.String(), "integrity error")
}

func TestConcurrentMovesCannotBuildACycle(t *testing.T) {
	e := setup(t)
	for round := 0; round < 5; round++ {
		a := e.create(personal(), "project", fmt.Sprintf("A%d", round))
		b := e.create(personal(), "project", fmt.Sprintf("B%d", round))
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i, mv := range [][2]string{{a.ID, b.ID}, {b.ID, a.ID}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = e.svc.Move(e.ctx, mv[0], &mv[1])
			}()
		}
		close(start)
		wg.Wait()
		failed := 0
		for _, err := range errs {
			if err != nil {
				assert.ErrorIs(t, err, space.ErrInvalid)
				failed++
			}
		}
		assert.Equal(t, 1, failed, "exactly one of the two moves must fail")
		path, err := e.svc.Ancestors(e.ctx, a.ID)
		require.NoError(t, err)
		assert.Equal(t, space.PersonalID, path[0].ID)
	}
	assert.NotContains(t, e.logs.String(), "integrity error")
}

func TestArchive(t *testing.T) {
	e := setup(t)
	a := e.create(personal(), "company", "A")
	b := e.create(&a.ID, "product", "B")
	c := e.create(&b.ID, "service", "C")

	d, err := e.svc.Archive(e.ctx, a.ID, false)
	require.NoError(t, err)
	assert.Equal(t, contracts.SpaceArchived, d.Status)
	got, _ := e.svc.Get(e.ctx, b.ID)
	assert.Equal(t, contracts.SpaceActive, got.Status, "no cascade unless asked")

	_, err = e.svc.Archive(e.ctx, a.ID, true)
	require.NoError(t, err)
	for _, id := range []string{b.ID, c.ID} {
		got, _ := e.svc.Get(e.ctx, id)
		assert.Equal(t, contracts.SpaceArchived, got.Status)
	}
	d, err = e.svc.Unarchive(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, contracts.SpaceActive, d.Status)
	got, _ = e.svc.Get(e.ctx, c.ID)
	assert.Equal(t, contracts.SpaceArchived, got.Status)
}

func TestRepositories(t *testing.T) {
	e := setup(t)
	parent := e.create(personal(), "product", "Plataforma")
	api := e.create(&parent.ID, "service", "api")

	first, err := e.svc.AddRepository(e.ctx, api.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/api.git"})
	require.NoError(t, err)
	assert.True(t, first.IsPrimary, "the first of a role is primary")
	assert.Equal(t, "main", first.DefaultBranch)
	second, err := e.svc.AddRepository(e.ctx, api.ID, contracts.AddRepositoryRequest{Role: "source", URL: "git@git.example.com:api-legacy.git", Label: "legacy"})
	require.NoError(t, err)
	assert.False(t, second.IsPrimary)
	docs, err := e.svc.AddRepository(e.ctx, api.ID, contracts.AddRepositoryRequest{Role: "docs", URL: "https://git.example.com/docs.git", DefaultBranch: "trunk"})
	require.NoError(t, err)
	assert.True(t, docs.IsPrimary, "primary is per role")

	_, err = e.svc.SetPrimary(e.ctx, api.ID, second.ID)
	require.NoError(t, err)
	repos, err := e.svc.Repositories(e.ctx, api.ID)
	require.NoError(t, err)
	primaries := map[string]int{}
	for _, r := range repos {
		if r.IsPrimary {
			primaries[r.Role]++
		}
	}
	assert.Equal(t, map[string]int{"source": 1, "docs": 1}, primaries)
	p, err := e.svc.GetPrimary(e.ctx, api.ID, "source")
	require.NoError(t, err)
	assert.Equal(t, second.ID, p.ID)

	// The unique partial index backs the rule.
	_, err = e.pool.Exec(e.ctx, `UPDATE space_repository SET is_primary = true WHERE id = $1`, first.ID)
	assert.Error(t, err)

	// Removing the primary promotes the other one.
	require.NoError(t, e.svc.RemoveRepository(e.ctx, api.ID, second.ID))
	p, err = e.svc.GetPrimary(e.ctx, api.ID, "source")
	require.NoError(t, err)
	assert.Equal(t, first.ID, p.ID)

	// Credentials are rejected.
	_, err = e.svc.AddRepository(e.ctx, api.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://me:token@git.example.com/api.git"})
	assert.ErrorIs(t, err, space.ErrInvalid)
	_, err = e.svc.AddRepository(e.ctx, api.ID, contracts.AddRepositoryRequest{Role: "nope", URL: "https://git.example.com/x.git"})
	assert.ErrorIs(t, err, space.ErrInvalid)
	bad := "https://tok@git.example.com/x.git"
	_, err = e.svc.UpdateRepository(e.ctx, api.ID, first.ID, contracts.UpdateRepositoryRequest{URL: &bad})
	assert.ErrorIs(t, err, space.ErrInvalid)

	// Changing the role of the only source leaves docs with two and source
	// with none.
	role := "docs"
	moved, err := e.svc.UpdateRepository(e.ctx, api.ID, first.ID, contracts.UpdateRepositoryRequest{Role: &role})
	require.NoError(t, err)
	assert.False(t, moved.IsPrimary, "docs already has a primary")
	_, err = e.svc.GetPrimary(e.ctx, api.ID, "source")
	assert.ErrorIs(t, err, space.ErrNotFound)
}

func TestGetPrimaryDoesNotLookAtAncestors(t *testing.T) {
	e := setup(t)
	parent := e.create(personal(), "product", "Plataforma")
	child := e.create(&parent.ID, "library", "sdk")
	_, err := e.svc.AddRepository(e.ctx, parent.ID, contracts.AddRepositoryRequest{Role: "source", URL: "https://git.example.com/p.git"})
	require.NoError(t, err)

	_, err = e.svc.GetPrimary(e.ctx, child.ID, "source")
	assert.ErrorIs(t, err, space.ErrNotFound)
	d, _ := e.svc.Get(e.ctx, child.ID)
	assert.False(t, d.HasPrimarySource)
	assert.Empty(t, d.Repositories)

	// Copying is an explicit action.
	repos, err := e.svc.CopyParentRepositories(e.ctx, child.ID)
	require.NoError(t, err)
	require.Len(t, repos, 1)
	assert.True(t, repos[0].IsPrimary)
	repos, err = e.svc.CopyParentRepositories(e.ctx, child.ID)
	require.NoError(t, err)
	assert.Len(t, repos, 1, "no duplicates")
}

func TestTags(t *testing.T) {
	e := setup(t)
	parent := e.create(personal(), "company", "Empresa")
	child := e.create(&parent.ID, "product", "Producto")
	urgent, err := e.svc.CreateTag(e.ctx, contracts.CreateTagRequest{Name: "Urgente", Color: "#f00"})
	require.NoError(t, err)
	_, err = e.svc.CreateTag(e.ctx, contracts.CreateTagRequest{Name: "urgente"})
	assert.ErrorIs(t, err, space.ErrConflict)
	_, err = e.svc.CreateTag(e.ctx, contracts.CreateTagRequest{Name: "uno"})
	require.NoError(t, err)

	found, err := e.svc.Tags(e.ctx, "UR", 0)
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, urgent.ID, found[0].ID)
	found, err = e.svc.Tags(e.ctx, "%", 0)
	require.NoError(t, err)
	assert.Empty(t, found)

	require.NoError(t, e.svc.AssignTag(e.ctx, parent.ID, urgent.ID))
	require.NoError(t, e.svc.AssignTag(e.ctx, parent.ID, urgent.ID))
	p, _ := e.svc.Get(e.ctx, parent.ID)
	require.Len(t, p.Tags, 1)
	c, _ := e.svc.Get(e.ctx, child.ID)
	assert.Empty(t, c.Tags, "tags are not inherited")

	renamed := "Muy urgente"
	_, err = e.svc.UpdateTag(e.ctx, urgent.ID, contracts.UpdateTagRequest{Name: &renamed})
	require.NoError(t, err)
	p, _ = e.svc.Get(e.ctx, parent.ID)
	assert.Equal(t, "Muy urgente", p.Tags[0].Name)

	require.NoError(t, e.svc.UnassignTag(e.ctx, parent.ID, urgent.ID))
	p, _ = e.svc.Get(e.ctx, parent.ID)
	assert.Empty(t, p.Tags)
	require.NoError(t, e.svc.AssignTag(e.ctx, parent.ID, urgent.ID))
	require.NoError(t, e.svc.DeleteTag(e.ctx, urgent.ID))
	p, _ = e.svc.Get(e.ctx, parent.ID)
	assert.Empty(t, p.Tags)
	assert.ErrorIs(t, e.svc.AssignTag(e.ctx, parent.ID, urgent.ID), space.ErrNotFound)
}

func TestListFilters(t *testing.T) {
	e := setup(t)
	company := e.create(personal(), "company", "Empresa X")
	product := e.create(&company.ID, "product", "Plataforma")
	api := e.create(&product.ID, "service", "api")
	sdk := e.create(&product.ID, "library", "sdk")
	other := e.create(personal(), "library", "utils")
	tag, err := e.svc.CreateTag(e.ctx, contracts.CreateTagRequest{Name: "go"})
	require.NoError(t, err)
	require.NoError(t, e.svc.AssignTag(e.ctx, sdk.ID, tag.ID))
	require.NoError(t, e.svc.AssignTag(e.ctx, other.ID, tag.ID))
	_, err = e.svc.Archive(e.ctx, api.ID, false)
	require.NoError(t, err)

	names := func(vs []contracts.SpaceView) []string {
		out := []string{}
		for _, v := range vs {
			out = append(out, v.Name)
		}
		return out
	}
	list := func(f space.Filter) []string {
		t.Helper()
		vs, err := e.svc.List(e.ctx, f)
		require.NoError(t, err)
		return names(vs)
	}

	// One level (lazy loading).
	assert.Equal(t, []string{"Empresa X", "utils"}, list(space.Filter{ParentID: personal()}))
	assert.Equal(t, []string{"utils"}, list(space.Filter{ParentID: personal(), Type: "library"}))
	// With descendants.
	assert.ElementsMatch(t, []string{"utils", "sdk"}, list(space.Filter{ParentID: personal(), Type: "library", IncludeDescendants: true}))
	assert.ElementsMatch(t, []string{"sdk"}, list(space.Filter{ParentID: &company.ID, Tag: "go", IncludeDescendants: true}))
	assert.ElementsMatch(t, []string{"sdk", "utils"}, list(space.Filter{Tag: tag.ID, IncludeDescendants: true}))
	assert.Empty(t, list(space.Filter{ParentID: &company.ID, Tag: "go"}))
	assert.Empty(t, list(space.Filter{Tag: "nonexistent", IncludeDescendants: true}))
	assert.Equal(t, []string{"api"}, list(space.Filter{Status: "archived", IncludeDescendants: true}))

	// Tree keeps the ancestors of the matches.
	tree, err := e.svc.List(e.ctx, space.Filter{Tag: "go", Tree: true})
	require.NoError(t, err)
	require.Len(t, tree, 1)
	assert.Equal(t, "Personal", tree[0].Name)
	assert.ElementsMatch(t, []string{"Empresa X", "utils"}, names(tree[0].Children))
	for _, c := range tree[0].Children {
		if c.Name == "Empresa X" {
			require.Len(t, c.Children, 1)
			assert.Equal(t, []string{"sdk"}, names(c.Children[0].Children))
		}
	}
	tree, err = e.svc.List(e.ctx, space.Filter{ParentID: &product.ID, Tree: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"api", "sdk"}, names(tree))

	_, err = e.svc.List(e.ctx, space.Filter{Type: "nope"})
	assert.ErrorIs(t, err, space.ErrInvalid)
}
