package planning

import (
	"context"

	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// checkSpace verifies that the notebook of an idea exists.
func checkSpace(ctx context.Context, q *db.Queries, id string) error {
	if !space.ValidID(id) {
		return invalidf("space_id %q is not a notebook id", id)
	}
	if _, err := q.GetSpace(ctx, id); err != nil {
		if store.IsNoRows(err) {
			return invalidf("notebook %s not found", id)
		}
		return err
	}
	return nil
}

// codeSource is where the code of an idea lives: the repo_path given to
// the idea (a path on the runner) or else the primary source repository of
// its own notebook (never of an ancestor), plus the docs and specs
// repositories of the notebook as context.
type codeSource struct {
	SpaceName string
	RepoPath  string
	RepoURL   string
	Branch    string
	Context   []contracts.ContextRepo
}

func (c codeSource) hasCode() bool { return c.RepoPath != "" || c.RepoURL != "" }

func codeOf(ctx context.Context, q *db.Queries, idea db.Idea) (codeSource, error) {
	src := codeSource{RepoPath: idea.RepoPath, Branch: idea.Branch}
	sp, err := q.GetSpace(ctx, idea.SpaceID)
	if err != nil {
		return src, err
	}
	src.SpaceName = sp.Name
	repos, err := q.ListSpaceRepositories(ctx, idea.SpaceID)
	if err != nil {
		return src, err
	}
	for _, r := range repos {
		switch {
		case r.Role == db.RepositoryRoleSource && r.IsPrimary && src.RepoPath == "":
			src.RepoURL = r.Url
			if src.Branch == "" {
				src.Branch = r.DefaultBranch
			}
		case r.Role == db.RepositoryRoleDocs || r.Role == db.RepositoryRoleSpecs:
			label := ""
			if r.Label != nil {
				label = *r.Label
			}
			src.Context = append(src.Context, contracts.ContextRepo{Role: string(r.Role), URL: r.Url, Branch: r.DefaultBranch, Label: label})
		}
	}
	return src, nil
}

// noSourceError is the error of a task that needs code in a notebook
// without it.
func noSourceError(src codeSource) error {
	return invalidf("El cuaderno %s no tiene repositorio source", src.SpaceName)
}
