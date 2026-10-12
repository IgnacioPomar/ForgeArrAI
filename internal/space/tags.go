package space

import (
	"context"
	"errors"
	"strings"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/uuid"
	"dor/pkg/contracts"
)

// Tags are free and cross the tree: they are independent of the type and
// are not inherited by children.

func tagView(t db.Tag) contracts.TagView {
	return contracts.TagView{ID: t.ID, Name: t.Name, Color: deref(t.Color), CreatedAt: t.CreatedAt}
}

func getTag(ctx context.Context, q *db.Queries, id string) (db.Tag, error) {
	if !ValidID(id) {
		return db.Tag{}, ErrNotFound
	}
	t, err := q.GetTag(ctx, id)
	if store.IsNoRows(err) {
		return t, ErrNotFound
	}
	return t, err
}

// findTag resolves a tag by id or, failing that, by name (case-insensitive).
func findTag(ctx context.Context, q *db.Queries, idOrName string) (db.Tag, error) {
	if ValidID(idOrName) {
		t, err := getTag(ctx, q, idOrName)
		if !errors.Is(err, ErrNotFound) {
			return t, err
		}
	}
	t, err := q.GetTagByName(ctx, idOrName)
	if store.IsNoRows(err) {
		return t, ErrNotFound
	}
	return t, err
}

func checkTagName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", invalidf("the tag name is required")
	}
	if len(name) > 100 {
		return "", invalidf("the tag name is longer than 100 bytes")
	}
	return name, nil
}

// CreateTag creates a tag; names are unique regardless of case.
func (s *Service) CreateTag(ctx context.Context, req contracts.CreateTagRequest) (contracts.TagView, error) {
	name, err := checkTagName(req.Name)
	if err != nil {
		return contracts.TagView{}, err
	}
	t := db.InsertTagParams{ID: uuid.NewV7(), Name: name, Color: optional(req.Color), CreatedAt: s.now()}
	if err := uniqueViolation(db.New(s.pool).InsertTag(ctx, t)); err != nil {
		return contracts.TagView{}, err
	}
	return tagView(db.Tag(t)), nil
}

// Tags lists the tags whose name starts with prefix (autocomplete), up to
// limit (default 50).
func (s *Service) Tags(ctx context.Context, prefix string, limit int) ([]contracts.TagView, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	// LIKE wildcards in the prefix are literal.
	prefix = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(prefix))
	rows, err := db.New(s.pool).ListTags(ctx, db.ListTagsParams{Prefix: prefix, Max: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]contracts.TagView, len(rows))
	for i, t := range rows {
		out[i] = tagView(t)
	}
	return out, nil
}

func (s *Service) UpdateTag(ctx context.Context, id string, req contracts.UpdateTagRequest) (contracts.TagView, error) {
	var view contracts.TagView
	err := s.tx(ctx, func(q *db.Queries) error {
		t, err := getTag(ctx, q, id)
		if err != nil {
			return err
		}
		if req.Name != nil {
			if t.Name, err = checkTagName(*req.Name); err != nil {
				return err
			}
		}
		if req.Color != nil {
			t.Color = optional(*req.Color)
		}
		if err := uniqueViolation(q.UpdateTag(ctx, db.UpdateTagParams{ID: id, Name: t.Name, Color: t.Color})); err != nil {
			return err
		}
		view = tagView(t)
		return nil
	})
	return view, err
}

// DeleteTag deletes a tag and unassigns it from every space.
func (s *Service) DeleteTag(ctx context.Context, id string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := getTag(ctx, q, id); err != nil {
			return err
		}
		return q.DeleteTag(ctx, id)
	})
}

// AssignTag tags a space (only that space). Assigning twice is a no-op.
func (s *Service) AssignTag(ctx context.Context, spaceID, tagID string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, spaceID, false); err != nil {
			return err
		}
		if _, err := getTag(ctx, q, tagID); err != nil {
			return err
		}
		return q.AssignTag(ctx, db.AssignTagParams{SpaceID: spaceID, TagID: tagID})
	})
}

func (s *Service) UnassignTag(ctx context.Context, spaceID, tagID string) error {
	if !ValidID(spaceID) || !ValidID(tagID) {
		return ErrNotFound
	}
	return db.New(s.pool).UnassignTag(ctx, db.UnassignTagParams{SpaceID: spaceID, TagID: tagID})
}
