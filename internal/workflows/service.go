// Package workflows is the service of the versioned flows and prompts: CRUD with
// drafts, validation and immutable publication, deterministic rendering of
// the prompt templates, and the resolution of the flow an idea runs
// (idea > closest notebook > global default).
package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/uuid"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// Action is what an Authorizer is asked about.
type Action string

const (
	ActionEditFlow   Action = "edit_flow"   // create, save draft, publish, rename
	ActionEditPrompt Action = "edit_prompt" // create, save draft, publish
	ActionAssignFlow Action = "assign_flow" // choose the flow of a notebook or idea
	ActionGlobalFlow Action = "global_flow" // change the global default
)

// Authorizer decides whether the caller may do an action. spaceID is the
// notebook the action is scoped to ("" for global ones). The platform has no
// notebook membership yet, so by default every caller that passed the API
// token may publish; this is the single place where that rule will live.
// Return ErrForbidden to refuse.
type Authorizer func(ctx context.Context, action Action, spaceID string) error

type Service struct {
	pool  *pgxpool.Pool
	clock func() time.Time
	log   *slog.Logger
	auth  Authorizer
}

func New(pool *pgxpool.Pool, auth Authorizer, clock func() time.Time, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{pool: pool, clock: clock, log: log, auth: auth}
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

func (s *Service) tx(ctx context.Context, fn func(q *db.Queries) error) error {
	return store.InTx(ctx, s.pool, fn)
}

func (s *Service) read(ctx context.Context, fn func(q *db.Queries) error) error {
	return store.Snapshot(ctx, s.pool, fn)
}

func (s *Service) authorize(ctx context.Context, a Action, spaceID string) error {
	if s.auth == nil {
		return nil
	}
	return s.auth(ctx, a, spaceID)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func notFound[T any](v T, err error) (T, error) {
	if store.IsNoRows(err) {
		return v, ErrNotFound
	}
	return v, err
}

func mapUnique(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23505" {
		return err
	}
	switch pg.ConstraintName {
	case "workflows_name":
		return conflictf("there is already a flow with that name in that scope")
	case "workflow_versions_draft", "skill_versions_draft":
		return conflictf("there is already a draft")
	case "skills_pkey":
		return conflictf("there is already a prompt with that key")
	}
	return conflictf("duplicate value (%s)", pg.ConstraintName)
}

// jsonObject checks raw is a JSON object and returns it compacted.
func jsonObject(raw json.RawMessage, what string) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, invalidf("%s must be a JSON object", what)
	}
	return raw, nil
}

func optionalJSON(raw json.RawMessage, what string) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	return jsonObject(raw, what)
}

// hasTests reports "delivery with tests" of a stored definition and its
// delivery profile.
func hasTests(def json.RawMessage) (bool, string) {
	d, err := workflowdef.Parse(def)
	if err != nil {
		return false, ""
	}
	return d.HasTests(), d.PolicyOf()
}

// ---- Flows ----

func (s *Service) flowView(ctx context.Context, q *db.Queries, f db.Workflow) (contracts.FlowView, error) {
	v := contracts.FlowView{
		ID: f.ID, SpaceID: f.SpaceID, Name: f.Name, GlobalDefault: f.GlobalDefault,
		CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt,
	}
	versions, err := q.ListWorkflowVersions(ctx, f.ID)
	if err != nil {
		return v, err
	}
	for _, ver := range versions {
		if ver.Status == contracts.VersionDraft {
			v.HasDraft = true
			continue
		}
		v.PublishedVersion = int(ver.Version)
		v.HasTests, v.Policy = hasTests(ver.DefinitionJson)
	}
	return v, nil
}

func versionView(v db.WorkflowVersion) contracts.FlowVersionView {
	has, policy := hasTests(v.DefinitionJson)
	return contracts.FlowVersionView{
		FlowID: v.WorkflowID, Version: int(v.Version), Status: v.Status,
		Definition: v.DefinitionJson, Layout: v.LayoutJson, HasTests: has, Policy: policy,
		CreatedAt: v.CreatedAt, PublishedAt: v.PublishedAt,
	}
}

// ListWorkflows returns every flow, or, with spaceID, the ones that notebook can
// use: its own, those of its ancestors and the global ones.
func (s *Service) ListWorkflows(ctx context.Context, spaceID string) ([]contracts.FlowView, error) {
	out := []contracts.FlowView{}
	err := s.read(ctx, func(q *db.Queries) error {
		var flows []db.Workflow
		if spaceID == "" {
			var err error
			if flows, err = q.ListAllWorkflows(ctx); err != nil {
				return err
			}
		} else {
			chain, err := spaceChain(ctx, q, spaceID)
			if err != nil {
				return err
			}
			ids := []*string{nil}
			for _, sp := range chain {
				id := sp.ID
				ids = append(ids, &id)
			}
			for _, id := range ids {
				part, err := q.ListWorkflowsForSpace(ctx, id)
				if err != nil {
					return err
				}
				flows = append(flows, part...)
			}
		}
		for _, f := range flows {
			v, err := s.flowView(ctx, q, f)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return nil
	})
	return out, err
}

func (s *Service) GetWorkflow(ctx context.Context, id string) (contracts.FlowDetail, error) {
	var d contracts.FlowDetail
	err := s.read(ctx, func(q *db.Queries) error {
		f, err := getFlow(ctx, q, id, false)
		if err != nil {
			return err
		}
		if d.FlowView, err = s.flowView(ctx, q, f); err != nil {
			return err
		}
		versions, err := q.ListWorkflowVersions(ctx, id)
		d.Versions = []contracts.FlowVersionView{}
		for _, v := range versions {
			d.Versions = append(d.Versions, versionView(v))
		}
		return err
	})
	return d, err
}

func getFlow(ctx context.Context, q *db.Queries, id string, forUpdate bool) (db.Workflow, error) {
	if !uuid.Valid(id) {
		return db.Workflow{}, ErrNotFound
	}
	if forUpdate {
		return notFound(q.GetWorkflowForUpdate(ctx, id))
	}
	return notFound(q.GetWorkflow(ctx, id))
}

// CreateWorkflow creates a flow with its first version as a draft.
func (s *Service) CreateWorkflow(ctx context.Context, req contracts.CreateFlowRequest) (contracts.FlowDetail, error) {
	name := trimmed(req.Name)
	if name == "" {
		return contracts.FlowDetail{}, invalidf("name is required")
	}
	def, err := jsonObject(req.Definition, "definition")
	if err != nil {
		return contracts.FlowDetail{}, err
	}
	layout, err := optionalJSON(req.Layout, "layout")
	if err != nil {
		return contracts.FlowDetail{}, err
	}
	var spaceID *string
	if req.SpaceID != nil && *req.SpaceID != "" {
		spaceID = req.SpaceID
	}
	if err := s.authorize(ctx, ActionEditFlow, deref(spaceID)); err != nil {
		return contracts.FlowDetail{}, err
	}
	id, now := uuid.NewV7(), s.now()
	err = s.tx(ctx, func(q *db.Queries) error {
		if spaceID != nil {
			if !uuid.Valid(*spaceID) {
				return invalidf("unknown notebook")
			}
			if _, err := q.GetSpace(ctx, *spaceID); err != nil {
				if store.IsNoRows(err) {
					return invalidf("unknown notebook")
				}
				return err
			}
		}
		if err := q.InsertWorkflow(ctx, db.InsertWorkflowParams{ID: id, SpaceID: spaceID, Name: name, CreatedAt: now}); err != nil {
			return mapUnique(err)
		}
		return mapUnique(q.InsertWorkflowVersion(ctx, db.InsertWorkflowVersionParams{
			WorkflowID: id, Version: 1, Status: contracts.VersionDraft, DefinitionJson: def, LayoutJson: layout, CreatedAt: now,
		}))
	})
	if err != nil {
		return contracts.FlowDetail{}, err
	}
	return s.GetWorkflow(ctx, id)
}

func (s *Service) RenameWorkflow(ctx context.Context, id string, req contracts.UpdateFlowRequest) (contracts.FlowDetail, error) {
	name := trimmed(req.Name)
	if name == "" {
		return contracts.FlowDetail{}, invalidf("name is required")
	}
	err := s.tx(ctx, func(q *db.Queries) error {
		f, err := getFlow(ctx, q, id, true)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, ActionEditFlow, deref(f.SpaceID)); err != nil {
			return err
		}
		return mapUnique(q.RenameWorkflow(ctx, db.RenameWorkflowParams{ID: id, Name: name, UpdatedAt: s.now()}))
	})
	if err != nil {
		return contracts.FlowDetail{}, err
	}
	return s.GetWorkflow(ctx, id)
}

// SaveWorkflowDraft replaces the draft, creating it (as the next version) when
// the flow has none.
func (s *Service) SaveWorkflowDraft(ctx context.Context, id string, req contracts.SaveFlowDraftRequest) (contracts.FlowVersionView, error) {
	def, err := jsonObject(req.Definition, "definition")
	if err != nil {
		return contracts.FlowVersionView{}, err
	}
	layout, err := optionalJSON(req.Layout, "layout")
	if err != nil {
		return contracts.FlowVersionView{}, err
	}
	return s.writeFlowDraft(ctx, id, def, layout, false)
}

// DuplicateWorkflowVersion copies a version into a new draft. It refuses when a
// draft already exists, so work in progress is never overwritten.
func (s *Service) DuplicateWorkflowVersion(ctx context.Context, id string, version int) (contracts.FlowVersionView, error) {
	var src db.WorkflowVersion
	err := s.read(ctx, func(q *db.Queries) error {
		if _, err := getFlow(ctx, q, id, false); err != nil {
			return err
		}
		var err error
		src, err = notFound(q.GetWorkflowVersion(ctx, db.GetWorkflowVersionParams{WorkflowID: id, Version: int32(version)}))
		return err
	})
	if err != nil {
		return contracts.FlowVersionView{}, err
	}
	return s.writeFlowDraft(ctx, id, src.DefinitionJson, src.LayoutJson, true)
}

func (s *Service) writeFlowDraft(ctx context.Context, id string, def, layout json.RawMessage, mustCreate bool) (contracts.FlowVersionView, error) {
	var out db.WorkflowVersion
	err := s.tx(ctx, func(q *db.Queries) error {
		f, err := getFlow(ctx, q, id, true)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, ActionEditFlow, deref(f.SpaceID)); err != nil {
			return err
		}
		now := s.now()
		draft, err := q.GetDraftWorkflowVersion(ctx, id)
		switch {
		case err == nil && mustCreate:
			return conflictf("the flow already has a draft (version %d)", draft.Version)
		case err == nil:
			if err := q.UpdateWorkflowDraft(ctx, db.UpdateWorkflowDraftParams{WorkflowID: id, Version: draft.Version, DefinitionJson: def, LayoutJson: layout}); err != nil {
				return err
			}
			out = draft
		case store.IsNoRows(err):
			n, err := q.LatestWorkflowVersionNumber(ctx, id)
			if err != nil {
				return err
			}
			out = db.WorkflowVersion{WorkflowID: id, Version: n + 1, Status: contracts.VersionDraft, CreatedAt: now}
			if err := q.InsertWorkflowVersion(ctx, db.InsertWorkflowVersionParams{
				WorkflowID: id, Version: out.Version, Status: out.Status, DefinitionJson: def, LayoutJson: layout, CreatedAt: now,
			}); err != nil {
				return mapUnique(err)
			}
		default:
			return err
		}
		out.DefinitionJson, out.LayoutJson = def, layout
		return q.TouchWorkflow(ctx, db.TouchWorkflowParams{ID: id, UpdatedAt: now})
	})
	if err != nil {
		return contracts.FlowVersionView{}, err
	}
	return versionView(out), nil
}

// ValidateDefinition checks a definition without storing it: the strict
// parse, the engine's validation for publishing (schema_version 3 or 4 and a
// publishable profile) and that every prompt it references is a published
// version. Problems are returned as issues, never as an error.
func (s *Service) ValidateDefinition(ctx context.Context, raw json.RawMessage) (contracts.ValidateFlowResponse, error) {
	resp := contracts.ValidateFlowResponse{Issues: []contracts.FlowIssue{}}
	def, err := workflowdef.Parse(raw)
	if err != nil {
		resp.Issues = append(resp.Issues, contracts.FlowIssue{Code: "invalid_definition", Detail: err.Error()})
		return resp, nil
	}
	var verr *workflowdef.ValidationError
	if err := workflowdef.ValidatePublishable(def); errors.As(err, &verr) {
		for _, i := range verr.Issues {
			resp.Issues = append(resp.Issues, contracts.FlowIssue{StepID: i.StepID, Tool: i.Tool, Check: i.Check, Gate: i.Gate, Code: string(i.Code), Detail: i.Detail})
		}
	}
	if def.SchemaVersion >= workflowdef.SchemaVersionWorkflow {
		err := s.read(ctx, func(q *db.Queries) error {
			for _, group := range [][]workflowdef.Step{def.Task, def.Final} {
				for _, st := range group {
					if st.Kind != workflowdef.KindAgent || st.Prompt == "" {
						continue
					}
					key, version, perr := workflowdef.ParseSkillRef(st.Prompt)
					if perr != nil {
						continue // already reported by Validate
					}
					pv, err := q.GetSkillVersion(ctx, db.GetSkillVersionParams{Key: key, Version: int32(version)})
					switch {
					case store.IsNoRows(err):
						resp.Issues = append(resp.Issues, contracts.FlowIssue{StepID: st.ID, Code: "unknown_prompt", Detail: fmt.Sprintf("prompt %s does not exist", st.Prompt)})
					case err != nil:
						return err
					case pv.Status != contracts.VersionPublished:
						resp.Issues = append(resp.Issues, contracts.FlowIssue{StepID: st.ID, Code: "unpublished_prompt", Detail: fmt.Sprintf("prompt %s is a draft: publish it first", st.Prompt)})
					}
				}
			}
			return nil
		})
		if err != nil {
			return resp, err
		}
	}
	resp.Valid = len(resp.Issues) == 0
	resp.HasTests, resp.Policy = def.HasTests(), def.PolicyOf()
	return resp, nil
}

// PublishWorkflow validates the draft and makes it an immutable published
// version. An invalid draft returns *InvalidWorkflowError and stays a draft.
func (s *Service) PublishWorkflow(ctx context.Context, id string) (contracts.FlowVersionView, error) {
	var out db.WorkflowVersion
	err := s.tx(ctx, func(q *db.Queries) error {
		f, err := getFlow(ctx, q, id, true)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, ActionEditFlow, deref(f.SpaceID)); err != nil {
			return err
		}
		draft, err := q.GetDraftWorkflowVersion(ctx, id)
		if store.IsNoRows(err) {
			return conflictf("the flow has no draft to publish")
		}
		if err != nil {
			return err
		}
		resp, err := s.ValidateDefinition(ctx, draft.DefinitionJson)
		if err != nil {
			return err
		}
		if !resp.Valid {
			return &InvalidWorkflowError{Issues: resp.Issues}
		}
		now := s.now()
		if err := q.PublishWorkflowVersion(ctx, db.PublishWorkflowVersionParams{WorkflowID: id, Version: draft.Version, PublishedAt: &now}); err != nil {
			return err
		}
		out = draft
		out.Status, out.PublishedAt = contracts.VersionPublished, &now
		s.log.Info("flow published", "flow", id, "version", draft.Version)
		return q.TouchWorkflow(ctx, db.TouchWorkflowParams{ID: id, UpdatedAt: now})
	})
	if err != nil {
		return contracts.FlowVersionView{}, err
	}
	return versionView(out), nil
}

// DiscardWorkflowDraft deletes the draft of a flow.
func (s *Service) DiscardWorkflowDraft(ctx context.Context, id string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		f, err := getFlow(ctx, q, id, true)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, ActionEditFlow, deref(f.SpaceID)); err != nil {
			return err
		}
		if _, err := notFound(q.GetDraftWorkflowVersion(ctx, id)); err != nil {
			return err
		}
		return q.DeleteWorkflowDraft(ctx, id)
	})
}

// Definition returns the parsed definition of a published version; this is
// what the circuit pins as flow_id@version.
func (s *Service) Definition(ctx context.Context, flowID string, version int) (workflowdef.Definition, error) {
	var def workflowdef.Definition
	err := s.read(ctx, func(q *db.Queries) error {
		if !uuid.Valid(flowID) {
			return ErrNotFound
		}
		v, err := notFound(q.GetWorkflowVersion(ctx, db.GetWorkflowVersionParams{WorkflowID: flowID, Version: int32(version)}))
		if err != nil {
			return err
		}
		if v.Status != contracts.VersionPublished {
			return invalidf("version %d of the flow is not published", version)
		}
		def, err = workflowdef.Parse(v.DefinitionJson)
		return err
	})
	return def, err
}
