package workflows

import (
	"context"
	"encoding/json"
	"fmt"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/uuid"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// maxDepth bounds the walk up the notebook tree, in case a stored parent
// loop slipped in.
const maxDepth = 64

// spaceChain returns the notebook and its ancestors, closest first.
func spaceChain(ctx context.Context, q *db.Queries, spaceID string) ([]db.Space, error) {
	var chain []db.Space
	seen := map[string]bool{}
	for id := &spaceID; id != nil && len(chain) < maxDepth; {
		if !uuid.Valid(*id) || seen[*id] {
			break
		}
		seen[*id] = true
		sp, err := q.GetSpace(ctx, *id)
		if store.IsNoRows(err) {
			if len(chain) == 0 {
				return nil, ErrNotFound
			}
			break
		}
		if err != nil {
			return nil, err
		}
		chain = append(chain, sp)
		id = sp.ParentID
	}
	return chain, nil
}

// usable returns the latest published version of a flow, 0 if it has none.
func usable(ctx context.Context, q *db.Queries, flowID string) (db.Workflow, db.WorkflowVersion, bool, error) {
	f, err := q.GetWorkflow(ctx, flowID)
	if store.IsNoRows(err) {
		return f, db.WorkflowVersion{}, false, nil
	}
	if err != nil {
		return f, db.WorkflowVersion{}, false, err
	}
	v, err := q.LatestPublishedWorkflowVersion(ctx, flowID)
	if store.IsNoRows(err) {
		return f, v, false, nil
	}
	return f, v, err == nil, err
}

func resolved(f db.Workflow, v db.WorkflowVersion, source, spaceID string) contracts.ResolvedFlow {
	has, policy := hasTests(v.DefinitionJson)
	r := contracts.ResolvedFlow{
		FlowID: f.ID, Name: f.Name, Version: int(v.Version), Source: source,
		SourceSpaceID: spaceID, HasTests: has, Policy: policy,
	}
	r.Runnable, r.NotRunnableReason = runnable(v.DefinitionJson, f.Name, int(v.Version))
	return r
}

// runnable reports whether new tasks can pin a version: schema v3 (the
// integrate lifecycle) and v4 (the idea branch lifecycle) run.
func runnable(def json.RawMessage, name string, version int) (bool, string) {
	d, err := workflowdef.Parse(def)
	if err != nil {
		return false, fmt.Sprintf("the flow %s@%d does not parse: %v", name, version, err)
	}
	if d.SchemaVersion != workflowdef.SchemaVersionChecks && d.SchemaVersion != workflowdef.SchemaVersion {
		return false, fmt.Sprintf("the flow %s@%d is v%d; publish a v%d version", name, version, d.SchemaVersion, workflowdef.SchemaVersion)
	}
	return true, ""
}

// resolve applies the precedence idea > closest notebook > global default.
// A level whose flow has no published version is skipped.
func resolve(ctx context.Context, q *db.Queries, ideaFlow *string, spaceID string) (contracts.ResolvedFlow, error) {
	if ideaFlow != nil {
		if f, v, ok, err := usable(ctx, q, *ideaFlow); err != nil {
			return contracts.ResolvedFlow{}, err
		} else if ok {
			return resolved(f, v, contracts.FlowSourceStory, ""), nil
		}
	}
	if spaceID != "" {
		chain, err := spaceChain(ctx, q, spaceID)
		if err != nil {
			return contracts.ResolvedFlow{}, err
		}
		for _, sp := range chain {
			if sp.DefaultWorkflowID == nil {
				continue
			}
			if f, v, ok, err := usable(ctx, q, *sp.DefaultWorkflowID); err != nil {
				return contracts.ResolvedFlow{}, err
			} else if ok {
				return resolved(f, v, contracts.FlowSourceSpace, sp.ID), nil
			}
		}
	}
	g, err := q.GetGlobalDefaultWorkflow(ctx)
	if store.IsNoRows(err) {
		return contracts.ResolvedFlow{}, conflictf("there is no global default flow")
	}
	if err != nil {
		return contracts.ResolvedFlow{}, err
	}
	f, v, ok, err := usable(ctx, q, g.ID)
	if err != nil {
		return contracts.ResolvedFlow{}, err
	}
	if !ok {
		return contracts.ResolvedFlow{}, conflictf("the global default flow has no published version")
	}
	return resolved(f, v, contracts.FlowSourceGlobal, ""), nil
}

// ResolveStory returns the flow an idea runs, pinned at the latest published
// version.
func (s *Service) ResolveStory(ctx context.Context, ideaID string) (contracts.ResolvedFlow, error) {
	var out contracts.ResolvedFlow
	err := s.read(ctx, func(q *db.Queries) error {
		idea, err := notFound(q.GetStory(ctx, ideaID))
		if err != nil {
			return err
		}
		out, err = resolve(ctx, q, idea.WorkflowID, idea.SpaceID)
		return err
	})
	return out, err
}

// ResolveSpace returns the flow ideas of a notebook run unless they choose
// another one. An empty spaceID gives the global default.
func (s *Service) ResolveSpace(ctx context.Context, spaceID string) (contracts.ResolvedFlow, error) {
	var out contracts.ResolvedFlow
	err := s.read(ctx, func(q *db.Queries) error {
		var err error
		out, err = resolve(ctx, q, nil, spaceID)
		return err
	})
	return out, err
}

// assignable checks a flow can be chosen from a notebook: it is global or
// belongs to the notebook or an ancestor, and has a published version.
func assignable(ctx context.Context, q *db.Queries, flowID, spaceID string) error {
	if !uuid.Valid(flowID) {
		return invalidf("unknown flow")
	}
	f, _, ok, err := usable(ctx, q, flowID)
	if err != nil {
		return err
	}
	if f.ID == "" {
		return invalidf("unknown flow")
	}
	if !ok {
		return invalidf("the flow has no published version")
	}
	if f.SpaceID == nil {
		return nil
	}
	if spaceID != "" {
		chain, err := spaceChain(ctx, q, spaceID)
		if err != nil {
			return err
		}
		for _, sp := range chain {
			if sp.ID == *f.SpaceID {
				return nil
			}
		}
	}
	return invalidf("the flow belongs to a notebook that is not this one or an ancestor of it")
}

// SetSpaceWorkflow chooses the default flow of a notebook, inherited by its
// children; nil clears it.
func (s *Service) SetSpaceWorkflow(ctx context.Context, spaceID string, flowID *string) error {
	if err := s.authorize(ctx, ActionAssignFlow, spaceID); err != nil {
		return err
	}
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := spaceChain(ctx, q, spaceID); err != nil {
			return err
		}
		if flowID != nil {
			if err := assignable(ctx, q, *flowID, spaceID); err != nil {
				return err
			}
		}
		return q.SetSpaceDefaultWorkflow(ctx, db.SetSpaceDefaultWorkflowParams{ID: spaceID, DefaultWorkflowID: flowID, UpdatedAt: s.now()})
	})
}

// SetStoryWorkflow overrides the flow of one idea; nil clears the override.
func (s *Service) SetStoryWorkflow(ctx context.Context, ideaID string, flowID *string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		idea, err := notFound(q.GetStoryForUpdate(ctx, ideaID))
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, ActionAssignFlow, idea.SpaceID); err != nil {
			return err
		}
		if flowID != nil {
			if err := assignable(ctx, q, *flowID, idea.SpaceID); err != nil {
				return err
			}
		}
		return q.SetStoryWorkflow(ctx, db.SetStoryWorkflowParams{ID: ideaID, WorkflowID: flowID})
	})
}

// SetGlobalDefault makes a global flow the default for notebooks and ideas
// that choose nothing.
func (s *Service) SetGlobalDefault(ctx context.Context, flowID string) error {
	if err := s.authorize(ctx, ActionGlobalFlow, ""); err != nil {
		return err
	}
	return s.tx(ctx, func(q *db.Queries) error {
		f, err := getFlow(ctx, q, flowID, true)
		if err != nil {
			return err
		}
		if f.SpaceID != nil {
			return invalidf("only a global flow can be the default")
		}
		if _, _, ok, err := usable(ctx, q, flowID); err != nil {
			return err
		} else if !ok {
			return invalidf("the flow has no published version")
		}
		now := s.now()
		if err := q.ClearGlobalDefaultWorkflow(ctx, now); err != nil {
			return err
		}
		return q.SetGlobalDefaultWorkflow(ctx, db.SetGlobalDefaultWorkflowParams{ID: flowID, UpdatedAt: now})
	})
}
