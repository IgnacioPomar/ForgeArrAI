package workflows

import (
	"context"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// elaboratorRole is the role of the prompt templates that can elaborate a
// story.
const elaboratorRole = "elaborator"

// notebookChain is spaceChain for a notebook that must exist: spaceChain
// returns an empty chain, not an error, for an id that is not a UUID.
func notebookChain(ctx context.Context, q *db.Queries, spaceID string) ([]db.Space, error) {
	chain, err := spaceChain(ctx, q, spaceID)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return nil, ErrNotFound
	}
	return chain, nil
}

// ResolveElaborationSkill returns the elaboration prompt the stories of a
// notebook use: the key of the closest notebook (the notebook itself, then
// its ancestors) that sets one and still has a published version, else the
// global template, each at its latest published version. It is read inside
// the transaction of the caller, which pins the result.
func ResolveElaborationSkill(ctx context.Context, q *db.Queries, spaceID string) (contracts.ElaborationPromptRef, error) {
	if spaceID != "" {
		chain, err := notebookChain(ctx, q, spaceID)
		if err != nil {
			return contracts.ElaborationPromptRef{}, err
		}
		for _, sp := range chain {
			if sp.ElaborationSkillKey == nil {
				continue
			}
			v, err := q.LatestPublishedSkillVersion(ctx, *sp.ElaborationSkillKey)
			if store.IsNoRows(err) {
				continue
			}
			if err != nil {
				return contracts.ElaborationPromptRef{}, err
			}
			return elaborationRef(v, contracts.ElaborationPromptSpace, sp.ID), nil
		}
	}
	v, err := q.LatestPublishedSkillVersion(ctx, contracts.ElaborationPromptKey)
	if store.IsNoRows(err) {
		return contracts.ElaborationPromptRef{}, conflictf("the global elaboration prompt %q has no published version", contracts.ElaborationPromptKey)
	}
	if err != nil {
		return contracts.ElaborationPromptRef{}, err
	}
	return elaborationRef(v, contracts.ElaborationPromptGlobal, ""), nil
}

func elaborationRef(v db.SkillVersion, source, spaceID string) contracts.ElaborationPromptRef {
	return contracts.ElaborationPromptRef{Key: v.Key, Version: int(v.Version), Sha256: v.Sha256, Source: source, SourceSpaceID: spaceID}
}

// ResolveSpaceElaborationSkill returns the elaboration prompt a notebook
// chooses (nil key: it inherits) and the one its stories use.
func (s *Service) ResolveSpaceElaborationSkill(ctx context.Context, spaceID string) (contracts.SpaceElaborationPromptView, error) {
	var out contracts.SpaceElaborationPromptView
	err := s.read(ctx, func(q *db.Queries) error {
		chain, err := notebookChain(ctx, q, spaceID)
		if err != nil {
			return err
		}
		out.Key = chain[0].ElaborationSkillKey
		out.Effective, err = ResolveElaborationSkill(ctx, q, spaceID)
		return err
	})
	return out, err
}

// ElaboratorSkillVersion checks that key names a skill of role elaborator with
// a published version and returns that latest published version. Its errors
// are ErrInvalid.
func ElaboratorSkillVersion(ctx context.Context, q *db.Queries, key string) (db.SkillVersion, error) {
	t, err := notFound(q.GetSkill(ctx, key))
	if err == ErrNotFound {
		return db.SkillVersion{}, invalidf("unknown prompt %q", key)
	}
	if err != nil {
		return db.SkillVersion{}, err
	}
	if t.Role != elaboratorRole {
		return db.SkillVersion{}, invalidf("prompt %q has role %q, not %q", t.Key, t.Role, elaboratorRole)
	}
	v, err := q.LatestPublishedSkillVersion(ctx, t.Key)
	if store.IsNoRows(err) {
		return db.SkillVersion{}, invalidf("prompt %q has no published version", t.Key)
	}
	return v, err
}

// SetSpaceElaborationSkill chooses the elaboration prompt template of a
// notebook, inherited by its children; nil clears it. The template must have
// the elaborator role and a published version.
func (s *Service) SetSpaceElaborationSkill(ctx context.Context, spaceID string, key *string) error {
	if err := s.authorize(ctx, ActionAssignFlow, spaceID); err != nil {
		return err
	}
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := notebookChain(ctx, q, spaceID); err != nil {
			return err
		}
		if key != nil {
			if _, err := ElaboratorSkillVersion(ctx, q, *key); err != nil {
				return err
			}
		}
		return q.SetSpaceElaborationSkill(ctx, db.SetSpaceElaborationSkillParams{ID: spaceID, ElaborationSkillKey: key, UpdatedAt: s.now()})
	})
}
