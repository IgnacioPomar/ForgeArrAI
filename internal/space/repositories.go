package space

import (
	"context"
	"slices"
	"strings"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/uuid"
	"dor/pkg/contracts"
)

func repoView(r db.SpaceRepository) contracts.SpaceRepositoryView {
	return contracts.SpaceRepositoryView{
		ID: r.ID, SpaceID: r.SpaceID, Role: string(r.Role), URL: r.Url,
		DefaultBranch: r.DefaultBranch, IsPrimary: r.IsPrimary, Label: deref(r.Label),
	}
}

func listRepositories(ctx context.Context, q *db.Queries, spaceID string) ([]contracts.SpaceRepositoryView, error) {
	rows, err := q.ListSpaceRepositories(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.SpaceRepositoryView, len(rows))
	for i, r := range rows {
		out[i] = repoView(r)
	}
	return out, nil
}

func checkRole(role string) error {
	if !slices.Contains(Roles, role) {
		return invalidf("unknown repository role %q", role)
	}
	return nil
}

func checkBranch(branch string) (string, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return "main", nil
	}
	if strings.ContainsAny(branch, " \t~^:?*[\\") || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") {
		return "", invalidf("invalid branch name %q", branch)
	}
	return branch, nil
}

// Repositories returns the repositories of a space (not of its ancestors).
func (s *Service) Repositories(ctx context.Context, spaceID string) ([]contracts.SpaceRepositoryView, error) {
	var out []contracts.SpaceRepositoryView
	err := s.read(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, spaceID, false); err != nil {
			return err
		}
		var err error
		out, err = listRepositories(ctx, q, spaceID)
		return err
	})
	return out, err
}

// AddRepository adds a repository to a space. The first repository of a
// role becomes its primary one; a primary one replaces the previous primary.
func (s *Service) AddRepository(ctx context.Context, spaceID string, req contracts.AddRepositoryRequest) (contracts.SpaceRepositoryView, error) {
	if err := checkRole(req.Role); err != nil {
		return contracts.SpaceRepositoryView{}, err
	}
	req.URL = strings.TrimSpace(req.URL)
	if err := CheckRepositoryURL(req.URL); err != nil {
		return contracts.SpaceRepositoryView{}, invalidf("%v", err)
	}
	branch, err := checkBranch(req.DefaultBranch)
	if err != nil {
		return contracts.SpaceRepositoryView{}, err
	}
	id := uuid.NewV7()
	var view contracts.SpaceRepositoryView
	err = s.tx(ctx, func(q *db.Queries) error {
		// Locking the space serializes the primary flags of its repositories.
		if _, err := getSpace(ctx, q, spaceID, true); err != nil {
			return err
		}
		repos, err := q.ListSpaceRepositories(ctx, spaceID)
		if err != nil {
			return err
		}
		role := db.RepositoryRole(req.Role)
		primary := req.IsPrimary || !slices.ContainsFunc(repos, func(r db.SpaceRepository) bool { return r.Role == role })
		if primary {
			if err := q.ClearPrimaryRepository(ctx, db.ClearPrimaryRepositoryParams{SpaceID: spaceID, Role: role}); err != nil {
				return err
			}
		}
		r := db.InsertSpaceRepositoryParams{ID: id, SpaceID: spaceID, Role: role, Url: req.URL, DefaultBranch: branch, IsPrimary: primary, Label: optional(req.Label)}
		if err := q.InsertSpaceRepository(ctx, r); err != nil {
			return err
		}
		view = repoView(db.SpaceRepository(r))
		return nil
	})
	return view, err
}

func getRepository(ctx context.Context, q *db.Queries, spaceID, repoID string) (db.SpaceRepository, error) {
	if !ValidID(spaceID) || !ValidID(repoID) {
		return db.SpaceRepository{}, ErrNotFound
	}
	r, err := q.GetSpaceRepository(ctx, db.GetSpaceRepositoryParams{ID: repoID, SpaceID: spaceID})
	if store.IsNoRows(err) {
		return r, ErrNotFound
	}
	return r, err
}

// UpdateRepository changes a repository. Marking it primary unmarks the
// previous primary of its role; unmarking it promotes another repository of
// the role, if there is one.
func (s *Service) UpdateRepository(ctx context.Context, spaceID, repoID string, req contracts.UpdateRepositoryRequest) (contracts.SpaceRepositoryView, error) {
	var view contracts.SpaceRepositoryView
	err := s.tx(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, spaceID, true); err != nil {
			return err
		}
		old, err := getRepository(ctx, q, spaceID, repoID)
		if err != nil {
			return err
		}
		r := old
		if req.Role != nil {
			if err := checkRole(*req.Role); err != nil {
				return err
			}
			r.Role = db.RepositoryRole(*req.Role)
		}
		if req.URL != nil {
			r.Url = strings.TrimSpace(*req.URL)
			if err := CheckRepositoryURL(r.Url); err != nil {
				return invalidf("%v", err)
			}
		}
		if req.DefaultBranch != nil {
			if r.DefaultBranch, err = checkBranch(*req.DefaultBranch); err != nil {
				return err
			}
		}
		if req.Label != nil {
			r.Label = optional(*req.Label)
		}
		if req.IsPrimary != nil {
			r.IsPrimary = *req.IsPrimary
		}
		if r.Role != old.Role && req.IsPrimary == nil {
			r.IsPrimary = false // decided by ensurePrimary in the new role
		}
		if r.IsPrimary && (!old.IsPrimary || r.Role != old.Role) {
			if err := q.ClearPrimaryRepository(ctx, db.ClearPrimaryRepositoryParams{SpaceID: spaceID, Role: r.Role}); err != nil {
				return err
			}
		}
		if err := q.UpdateSpaceRepository(ctx, db.UpdateSpaceRepositoryParams{
			ID: r.ID, Role: r.Role, Url: r.Url, DefaultBranch: r.DefaultBranch, IsPrimary: r.IsPrimary, Label: r.Label,
		}); err != nil {
			return err
		}
		if err := ensurePrimary(ctx, q, spaceID, old.Role, repoID); err != nil {
			return err
		}
		if err := ensurePrimary(ctx, q, spaceID, r.Role, repoID); err != nil {
			return err
		}
		r, err = getRepository(ctx, q, spaceID, repoID)
		view = repoView(r)
		return err
	})
	return view, err
}

// SetPrimary makes a repository the primary one of its role.
func (s *Service) SetPrimary(ctx context.Context, spaceID, repoID string) (contracts.SpaceRepositoryView, error) {
	yes := true
	return s.UpdateRepository(ctx, spaceID, repoID, contracts.UpdateRepositoryRequest{IsPrimary: &yes})
}

// RemoveRepository deletes a repository; if it was primary, the oldest
// remaining repository of its role becomes primary.
func (s *Service) RemoveRepository(ctx context.Context, spaceID, repoID string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := getSpace(ctx, q, spaceID, true); err != nil {
			return err
		}
		r, err := getRepository(ctx, q, spaceID, repoID)
		if err != nil {
			return err
		}
		if err := q.DeleteSpaceRepository(ctx, repoID); err != nil {
			return err
		}
		return ensurePrimary(ctx, q, spaceID, r.Role, "")
	})
}

// ensurePrimary marks a primary repository in a role that has repositories
// but none primary, preferring one other than avoid.
func ensurePrimary(ctx context.Context, q *db.Queries, spaceID string, role db.RepositoryRole, avoid string) error {
	repos, err := q.ListSpaceRepositories(ctx, spaceID)
	if err != nil {
		return err
	}
	repos = slices.DeleteFunc(repos, func(r db.SpaceRepository) bool { return r.Role != role })
	if len(repos) == 0 || slices.ContainsFunc(repos, func(r db.SpaceRepository) bool { return r.IsPrimary }) {
		return nil
	}
	pick := repos[0]
	for _, r := range repos {
		if r.ID != avoid {
			pick = r
			break
		}
	}
	pick.IsPrimary = true
	return q.UpdateSpaceRepository(ctx, db.UpdateSpaceRepositoryParams{
		ID: pick.ID, Role: pick.Role, Url: pick.Url, DefaultBranch: pick.DefaultBranch, IsPrimary: true, Label: pick.Label,
	})
}

// GetPrimary returns the primary repository of a role in the space itself:
// repositories are not inherited from ancestors. ErrNotFound if there is
// none.
func (s *Service) GetPrimary(ctx context.Context, spaceID, role string) (contracts.SpaceRepositoryView, error) {
	var view contracts.SpaceRepositoryView
	err := s.read(ctx, func(q *db.Queries) error {
		r, err := PrimaryRepository(ctx, q, spaceID, role)
		view = repoView(r)
		return err
	})
	return view, err
}

// PrimaryRepository is GetPrimary inside the caller's transaction.
func PrimaryRepository(ctx context.Context, q *db.Queries, spaceID, role string) (db.SpaceRepository, error) {
	if !ValidID(spaceID) {
		return db.SpaceRepository{}, ErrNotFound
	}
	r, err := q.GetPrimaryRepository(ctx, db.GetPrimaryRepositoryParams{SpaceID: spaceID, Role: db.RepositoryRole(role)})
	if store.IsNoRows(err) {
		return r, ErrNotFound
	}
	return r, err
}

// CopyParentRepositories copies the repositories of the parent into the
// space, skipping URLs it already has. Repositories are never inherited:
// this is the explicit action the UI offers to children without any.
func (s *Service) CopyParentRepositories(ctx context.Context, spaceID string) ([]contracts.SpaceRepositoryView, error) {
	var out []contracts.SpaceRepositoryView
	err := s.tx(ctx, func(q *db.Queries) error {
		sp, err := getSpace(ctx, q, spaceID, true)
		if err != nil {
			return err
		}
		if sp.ParentID == nil {
			return invalidf("the notebook has no parent")
		}
		own, err := q.ListSpaceRepositories(ctx, spaceID)
		if err != nil {
			return err
		}
		parent, err := q.ListSpaceRepositories(ctx, *sp.ParentID)
		if err != nil {
			return err
		}
		for _, r := range parent {
			if slices.ContainsFunc(own, func(o db.SpaceRepository) bool { return o.Url == r.Url && o.Role == r.Role }) {
				continue
			}
			hasRole := slices.ContainsFunc(own, func(o db.SpaceRepository) bool { return o.Role == r.Role })
			c := db.InsertSpaceRepositoryParams{
				ID: uuid.NewV7(), SpaceID: spaceID, Role: r.Role, Url: r.Url, DefaultBranch: r.DefaultBranch,
				IsPrimary: r.IsPrimary && !hasRole, Label: r.Label,
			}
			if err := q.InsertSpaceRepository(ctx, c); err != nil {
				return err
			}
			own = append(own, db.SpaceRepository(c))
		}
		for _, role := range Roles {
			if err := ensurePrimary(ctx, q, spaceID, db.RepositoryRole(role), ""); err != nil {
				return err
			}
		}
		out, err = listRepositories(ctx, q, spaceID)
		return err
	})
	return out, err
}
