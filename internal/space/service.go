package space

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/uuid"
	"dor/pkg/contracts"
)

var (
	ErrNotFound = errors.New("space: not found")
	ErrInvalid  = errors.New("space: invalid request")
	ErrConflict = errors.New("space: conflict")
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// Service is the notebook service: the tree (SpaceService of the plan), the
// repositories of each space and the tags.
type Service struct {
	pool  *pgxpool.Pool
	clock func() time.Time
	log   *slog.Logger
}

func New(pool *pgxpool.Pool, clock func() time.Time, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{pool: pool, clock: clock, log: log}
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

func (s *Service) tx(ctx context.Context, fn func(q *db.Queries) error) error {
	return store.InTx(ctx, s.pool, fn)
}

func (s *Service) read(ctx context.Context, fn func(q *db.Queries) error) error {
	return store.Snapshot(ctx, s.pool, fn)
}

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidID reports whether id has the UUID text form; anything else cannot
// name a space, repository or tag.
func ValidID(id string) bool { return uuidRE.MatchString(id) }

func getSpace(ctx context.Context, q *db.Queries, id string, forUpdate bool) (db.Space, error) {
	if !ValidID(id) {
		return db.Space{}, ErrNotFound
	}
	var sp db.Space
	var err error
	if forUpdate {
		sp, err = q.GetSpaceForUpdate(ctx, id)
	} else {
		sp, err = q.GetSpace(ctx, id)
	}
	if store.IsNoRows(err) {
		return db.Space{}, ErrNotFound
	}
	return sp, err
}

// uniqueViolation maps a unique index violation to a conflict that names
// what is duplicated, and returns other errors unchanged.
func uniqueViolation(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23505" {
		return err
	}
	switch pg.ConstraintName {
	case "space_sibling_name":
		return conflictf("there is already a notebook with that name at that level")
	case "space_sibling_slug":
		return conflictf("there is already a notebook with that slug at that level")
	case "tag_name":
		return conflictf("there is already a tag with that name")
	default:
		return conflictf("duplicate value (%s)", pg.ConstraintName)
	}
}

func optional(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func checkStatus(st string) error {
	if !slices.Contains(Statuses, st) {
		return invalidf("unknown status %q", st)
	}
	return nil
}

func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", invalidf("name is required")
	}
	if len(name) > 200 {
		return "", invalidf("name is longer than 200 bytes")
	}
	return name, nil
}

func checkSlug(slug, name string) (string, error) {
	if strings.TrimSpace(slug) == "" {
		slug = name
	}
	slug = Slugify(slug)
	if slug == "" {
		return "", invalidf("the slug is empty: use letters or digits")
	}
	return slug, nil
}

// parentType returns the type of the parent (Root for none), checking that
// it exists.
func parentType(ctx context.Context, q *db.Queries, parentID *string) (string, error) {
	if parentID == nil {
		return Root, nil
	}
	parent, err := getSpace(ctx, q, *parentID, false)
	if errors.Is(err, ErrNotFound) {
		return "", invalidf("parent %s not found", *parentID)
	}
	return string(parent.Type), err
}

func warnings(child, parent string) []string {
	if w := NestingWarning(child, parent); w != "" {
		return []string{w}
	}
	return nil
}

// Create adds a space at any depth. The response carries warnings when the
// nesting is not a suggested one.
func (s *Service) Create(ctx context.Context, req contracts.CreateSpaceRequest) (contracts.SpaceDetail, error) {
	if !validType(req.Type) {
		return contracts.SpaceDetail{}, invalidf("unknown type %q", req.Type)
	}
	name, err := checkName(req.Name)
	if err != nil {
		return contracts.SpaceDetail{}, err
	}
	slug, err := checkSlug(req.Slug, name)
	if err != nil {
		return contracts.SpaceDetail{}, err
	}
	if req.Status == "" {
		req.Status = contracts.SpaceActive
	}
	if err := checkStatus(req.Status); err != nil {
		return contracts.SpaceDetail{}, err
	}
	if req.ParentID != nil && *req.ParentID == "" {
		req.ParentID = nil
	}
	id := uuid.NewV7()
	var warns []string
	err = s.tx(ctx, func(q *db.Queries) error {
		pt, err := parentType(ctx, q, req.ParentID)
		if err != nil {
			return err
		}
		warns = warnings(req.Type, pt)
		return uniqueViolation(q.InsertSpace(ctx, db.InsertSpaceParams{
			ID: id, ParentID: req.ParentID, Type: db.SpaceType(req.Type), Name: name, Slug: slug,
			Description: optional(req.Description), Status: db.SpaceStatus(req.Status),
			Color: optional(req.Color), Icon: optional(req.Icon), Now: s.now(),
		}))
	})
	if err != nil {
		return contracts.SpaceDetail{}, err
	}
	detail, err := s.Get(ctx, id)
	detail.Warnings = warns
	return detail, err
}

// Update changes the given fields. A new type is checked against the
// parent and produces warnings, never an error.
func (s *Service) Update(ctx context.Context, id string, req contracts.UpdateSpaceRequest) (contracts.SpaceDetail, error) {
	var warns []string
	err := s.tx(ctx, func(q *db.Queries) error {
		sp, err := getSpace(ctx, q, id, true)
		if err != nil {
			return err
		}
		p := db.UpdateSpaceParams{
			ID: id, Type: sp.Type, Name: sp.Name, Slug: sp.Slug, Description: sp.Description,
			Status: sp.Status, Color: sp.Color, Icon: sp.Icon, UpdatedAt: s.now(),
		}
		if req.Type != nil {
			if !validType(*req.Type) {
				return invalidf("unknown type %q", *req.Type)
			}
			p.Type = db.SpaceType(*req.Type)
			if p.Type != sp.Type {
				pt, err := parentType(ctx, q, sp.ParentID)
				if err != nil {
					return err
				}
				warns = warnings(*req.Type, pt)
			}
		}
		if req.Name != nil {
			if p.Name, err = checkName(*req.Name); err != nil {
				return err
			}
		}
		if req.Slug != nil {
			if p.Slug, err = checkSlug(*req.Slug, p.Name); err != nil {
				return err
			}
		}
		if req.Status != nil {
			if err := checkStatus(*req.Status); err != nil {
				return err
			}
			p.Status = db.SpaceStatus(*req.Status)
		}
		if req.Description != nil {
			p.Description = optional(*req.Description)
		}
		if req.Color != nil {
			p.Color = optional(*req.Color)
		}
		if req.Icon != nil {
			p.Icon = optional(*req.Icon)
		}
		if req.DefaultRisk != nil {
			risk := strings.TrimSpace(*req.DefaultRisk)
			if risk != "" && !slices.Contains(contracts.RiskLevels, risk) {
				return invalidf("unknown risk %q (want one of %v)", risk, contracts.RiskLevels)
			}
			if err := q.SetSpaceDefaultRisk(ctx, db.SetSpaceDefaultRiskParams{ID: id, DefaultRisk: optional(risk), UpdatedAt: p.UpdatedAt}); err != nil {
				return err
			}
		}
		return uniqueViolation(q.UpdateSpace(ctx, p))
	})
	if err != nil {
		return contracts.SpaceDetail{}, err
	}
	detail, err := s.Get(ctx, id)
	detail.Warnings = warns
	return detail, err
}

// Delete removes a space without children nor work; anything else must be
// archived instead.
func (s *Service) Delete(ctx context.Context, id string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, id, true); err != nil {
			return err
		}
		children, err := q.ListSpaceChildren(ctx, &id)
		if err != nil {
			return err
		}
		if len(children) > 0 {
			return conflictf("the notebook has %d child notebooks: archive it instead", len(children))
		}
		ideas, err := q.CountSpaceStories(ctx, id)
		if err != nil {
			return err
		}
		if ideas > 0 {
			return conflictf("the notebook has %d ideas: archive it instead", ideas)
		}
		return q.DeleteSpace(ctx, id)
	})
}

// Move puts a space under parentID (nil: top level). The new parent cannot
// be the space itself nor one of its descendants. Moves are serialized and
// the space is locked, so two concurrent moves cannot build a cycle between
// them. A nesting that is not suggested only adds warnings.
func (s *Service) Move(ctx context.Context, id string, parentID *string) (contracts.SpaceDetail, error) {
	if parentID != nil && *parentID == "" {
		parentID = nil
	}
	var warns []string
	err := s.tx(ctx, func(q *db.Queries) error {
		if err := q.LockSpaceTree(ctx); err != nil {
			return err
		}
		sp, err := getSpace(ctx, q, id, true)
		if err != nil {
			return err
		}
		if parentID != nil {
			if *parentID == id {
				return invalidf("a notebook cannot be its own parent")
			}
			if _, err := parentType(ctx, q, parentID); err != nil {
				return err
			}
			// The new parent and its ancestors must not include the space.
			path, err := s.ancestors(ctx, q, *parentID)
			if err != nil {
				return err
			}
			for _, a := range path {
				if a.ID == id {
					return invalidf("a notebook cannot be moved under one of its descendants")
				}
			}
		}
		pt, err := parentType(ctx, q, parentID)
		if err != nil {
			return err
		}
		warns = warnings(string(sp.Type), pt)
		return uniqueViolation(q.SetSpaceParent(ctx, db.SetSpaceParentParams{ID: id, ParentID: parentID, UpdatedAt: s.now()}))
	})
	if err != nil {
		return contracts.SpaceDetail{}, err
	}
	detail, err := s.Get(ctx, id)
	detail.Warnings = warns
	return detail, err
}

// Archive archives the space and, with cascade, all its descendants.
func (s *Service) Archive(ctx context.Context, id string, cascade bool) (contracts.SpaceDetail, error) {
	return s.setStatus(ctx, id, contracts.SpaceArchived, cascade)
}

// Unarchive makes an archived space active again (only that space).
func (s *Service) Unarchive(ctx context.Context, id string) (contracts.SpaceDetail, error) {
	return s.setStatus(ctx, id, contracts.SpaceActive, false)
}

func (s *Service) setStatus(ctx context.Context, id, status string, cascade bool) (contracts.SpaceDetail, error) {
	err := s.tx(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, id, true); err != nil {
			return err
		}
		ids := []string{id}
		if cascade {
			var err error
			if ids, err = s.descendantIDs(ctx, q, id); err != nil {
				return err
			}
		}
		return q.SetSpacesStatus(ctx, db.SetSpacesStatusParams{Ids: ids, Status: db.SpaceStatus(status), UpdatedAt: s.now()})
	})
	if err != nil {
		return contracts.SpaceDetail{}, err
	}
	return s.Get(ctx, id)
}

// Get returns a space with its breadcrumb, repositories and children.
func (s *Service) Get(ctx context.Context, id string) (contracts.SpaceDetail, error) {
	var detail contracts.SpaceDetail
	err := s.read(ctx, func(q *db.Queries) error {
		sp, err := getSpace(ctx, q, id, false)
		if err != nil {
			return err
		}
		views, err := s.views(ctx, q, []db.Space{sp})
		if err != nil {
			return err
		}
		detail.SpaceView = views[0]
		path, err := s.ancestors(ctx, q, id)
		if err != nil {
			return err
		}
		detail.Ancestors = []contracts.SpaceRef{}
		for _, a := range path {
			if a.ID == id {
				break
			}
			detail.Ancestors = append(detail.Ancestors, contracts.SpaceRef{ID: a.ID, Type: string(a.Type), Name: a.Name, Slug: a.Slug})
		}
		if detail.Repositories, err = listRepositories(ctx, q, id); err != nil {
			return err
		}
		children, err := q.ListSpaceChildren(ctx, &id)
		if err != nil {
			return err
		}
		detail.Children, err = s.views(ctx, q, children)
		return err
	})
	return detail, err
}

// Ancestors returns the breadcrumb of a space: its ancestors, root first,
// and the space itself last.
func (s *Service) Ancestors(ctx context.Context, id string) ([]contracts.SpaceRef, error) {
	var refs []contracts.SpaceRef
	err := s.read(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, id, false); err != nil {
			return err
		}
		path, err := s.ancestors(ctx, q, id)
		for _, a := range path {
			refs = append(refs, contracts.SpaceRef{ID: a.ID, Type: string(a.Type), Name: a.Name, Slug: a.Slug})
		}
		return err
	})
	return refs, err
}

// DescendantIDs returns the space and every space below it.
func (s *Service) DescendantIDs(ctx context.Context, id string) ([]string, error) {
	var ids []string
	err := s.read(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, id, false); err != nil {
			return err
		}
		var err error
		ids, err = s.descendantIDs(ctx, q, id)
		return err
	})
	return ids, err
}

// ancestors returns the space and its ancestors, root first. A cycle in the
// stored parents ends the walk and is logged as an integrity error.
func (s *Service) ancestors(ctx context.Context, q *db.Queries, id string) ([]db.SpaceAncestorsRow, error) {
	rows, err := q.SpaceAncestors(ctx, id)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(r db.SpaceAncestorsRow) bool {
		if r.IsCycle {
			s.log.Error("space tree integrity error: cycle in the ancestors", "space_id", id, "repeated_id", r.ID)
		}
		return r.IsCycle
	}), nil
}

// subtree returns the spaces under rootID (root included) or under every
// root when rootID is nil, by depth. Cycles are logged and cut.
func (s *Service) subtree(ctx context.Context, q *db.Queries, rootID *string) ([]db.SpaceSubtreeRow, error) {
	rows, err := q.SpaceSubtree(ctx, rootID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(r db.SpaceSubtreeRow) bool {
		if r.IsCycle {
			s.log.Error("space tree integrity error: cycle in the descendants", "root_id", deref(rootID), "repeated_id", r.ID)
		}
		return r.IsCycle
	}), nil
}

func (s *Service) descendantIDs(ctx context.Context, q *db.Queries, id string) ([]string, error) {
	rows, err := s.subtree(ctx, q, &id)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids, nil
}

func subtreeSpace(r db.SpaceSubtreeRow) db.Space {
	return db.Space{
		ID: r.ID, ParentID: r.ParentID, Type: r.Type, Name: r.Name, Slug: r.Slug, Description: r.Description,
		Status: r.Status, Color: r.Color, Icon: r.Icon, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// views builds the views of spaces with their tags, child counts and
// whether they have a primary source repository.
func (s *Service) views(ctx context.Context, q *db.Queries, spaces []db.Space) ([]contracts.SpaceView, error) {
	views := make([]contracts.SpaceView, len(spaces))
	if len(spaces) == 0 {
		return views, nil
	}
	ids := make([]string, len(spaces))
	for i, sp := range spaces {
		ids[i] = sp.ID
	}
	tags, err := q.TagsOfSpaces(ctx, ids)
	if err != nil {
		return nil, err
	}
	byspace := map[string][]contracts.TagView{}
	for _, t := range tags {
		byspace[t.SpaceID] = append(byspace[t.SpaceID], contracts.TagView{ID: t.ID, Name: t.Name, Color: deref(t.Color), CreatedAt: t.CreatedAt})
	}
	counts, err := q.CountSpaceChildren(ctx, ids)
	if err != nil {
		return nil, err
	}
	children := map[string]int{}
	for _, c := range counts {
		children[c.ID] = int(c.Children)
	}
	withSource, err := q.SpacesWithPrimarySource(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i, sp := range spaces {
		t := byspace[sp.ID]
		if t == nil {
			t = []contracts.TagView{}
		}
		views[i] = contracts.SpaceView{
			ID: sp.ID, ParentID: sp.ParentID, Type: string(sp.Type), Name: sp.Name, Slug: sp.Slug,
			Description: deref(sp.Description), Status: string(sp.Status), Color: deref(sp.Color), Icon: deref(sp.Icon),
			Tags: t, ChildCount: children[sp.ID], HasPrimarySource: slices.Contains(withSource, sp.ID),
			DefaultRisk: deref(sp.DefaultRisk),
			CreatedAt:   sp.CreatedAt, UpdatedAt: sp.UpdatedAt,
		}
	}
	return views, nil
}

// Filter selects spaces in List.
type Filter struct {
	// ParentID is the space whose children are listed; nil lists the top
	// level.
	ParentID *string
	Type     string
	Status   string
	// Tag is a tag id or name.
	Tag string
	// IncludeDescendants lists every level below ParentID, not only the
	// first one.
	IncludeDescendants bool
	// Tree returns the levels below ParentID nested in Children. Filtered
	// trees keep the ancestors of the matching spaces.
	Tree bool
}

// List returns one level of the tree (for lazy loading), every descendant
// or the nested tree, filtered by type, status and tag.
func (s *Service) List(ctx context.Context, f Filter) ([]contracts.SpaceView, error) {
	if f.ParentID != nil && *f.ParentID == "" {
		f.ParentID = nil
	}
	if f.Type != "" && !validType(f.Type) {
		return nil, invalidf("unknown type %q", f.Type)
	}
	if f.Status != "" {
		if err := checkStatus(f.Status); err != nil {
			return nil, err
		}
	}
	var out []contracts.SpaceView
	err := s.read(ctx, func(q *db.Queries) error {
		if f.ParentID != nil {
			if _, err := getSpace(ctx, q, *f.ParentID, false); err != nil {
				return err
			}
		}
		match, err := s.matcher(ctx, q, f)
		if err != nil {
			return err
		}
		if !f.Tree && !f.IncludeDescendants {
			children, err := q.ListSpaceChildren(ctx, f.ParentID)
			if err != nil {
				return err
			}
			children = slices.DeleteFunc(children, func(sp db.Space) bool { return !match(sp) })
			out, err = s.views(ctx, q, children)
			return err
		}

		rows, err := s.subtree(ctx, q, f.ParentID)
		if err != nil {
			return err
		}
		base := 0
		if f.ParentID != nil {
			base = 1 // the parent itself is not listed
		}
		var spaces []db.Space
		var depths []int
		for _, r := range rows {
			if int(r.Depth) >= base {
				spaces = append(spaces, subtreeSpace(r))
				depths = append(depths, int(r.Depth)-base)
			}
		}
		if !f.Tree {
			var kept []db.Space
			var keptDepth []int
			for i, sp := range spaces {
				if match(sp) {
					kept, keptDepth = append(kept, sp), append(keptDepth, depths[i])
				}
			}
			out, err = s.views(ctx, q, kept)
			for i := range out {
				out[i].Depth = keptDepth[i]
			}
			return err
		}

		// Tree: keep matching spaces and their ancestors.
		parentOf := map[string]*string{}
		for _, sp := range spaces {
			parentOf[sp.ID] = sp.ParentID
		}
		keep := map[string]bool{}
		for _, sp := range spaces {
			if !match(sp) {
				continue
			}
			for id := &sp.ID; id != nil && !keep[*id]; id = parentOf[*id] {
				if _, listed := parentOf[*id]; !listed {
					break
				}
				keep[*id] = true
			}
		}
		var kept []db.Space
		var keptDepth []int
		for i, sp := range spaces {
			if keep[sp.ID] {
				kept, keptDepth = append(kept, sp), append(keptDepth, depths[i])
			}
		}
		views, err := s.views(ctx, q, kept)
		if err != nil {
			return err
		}
		for i := range views {
			views[i].Depth = keptDepth[i]
		}
		out = nest(views)
		return nil
	})
	if out == nil {
		out = []contracts.SpaceView{}
	}
	return out, err
}

// nest builds the forest of views listed by depth: each view goes under the
// listed view that is its parent.
func nest(views []contracts.SpaceView) []contracts.SpaceView {
	children := map[string][]int{}
	listed := map[string]bool{}
	for _, v := range views {
		listed[v.ID] = true
	}
	var roots []int
	for i, v := range views {
		if v.ParentID != nil && listed[*v.ParentID] {
			children[*v.ParentID] = append(children[*v.ParentID], i)
		} else {
			roots = append(roots, i)
		}
	}
	var build func(i int) contracts.SpaceView
	build = func(i int) contracts.SpaceView {
		v := views[i]
		for _, c := range children[v.ID] {
			v.Children = append(v.Children, build(c))
		}
		return v
	}
	out := make([]contracts.SpaceView, 0, len(roots))
	for _, i := range roots {
		out = append(out, build(i))
	}
	return out
}

// matcher returns the predicate of the type, status and tag filters.
func (s *Service) matcher(ctx context.Context, q *db.Queries, f Filter) (func(db.Space) bool, error) {
	var tagged map[string]bool
	if f.Tag != "" {
		tagged = map[string]bool{}
		tag, err := findTag(ctx, q, f.Tag)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if err == nil {
			ids, err := q.SpacesWithTag(ctx, tag.ID)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				tagged[id] = true
			}
		}
	}
	return func(sp db.Space) bool {
		return (f.Type == "" || string(sp.Type) == f.Type) &&
			(f.Status == "" || string(sp.Status) == f.Status) &&
			(tagged == nil || tagged[sp.ID])
	}, nil
}
