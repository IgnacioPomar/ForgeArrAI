package flows

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/workflow"
	"dor/pkg/contracts"
)

var keyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (s *Service) promptView(ctx context.Context, q *db.Queries, t db.PromptTemplate) (contracts.PromptTemplateView, error) {
	v := contracts.PromptTemplateView{Key: t.Key, Name: t.Name, Role: t.Role, CreatedAt: t.CreatedAt}
	versions, err := q.ListPromptVersions(ctx, t.Key)
	for _, ver := range versions {
		if ver.Status == contracts.VersionDraft {
			v.HasDraft = true
		} else {
			v.PublishedVersion = int(ver.Version)
		}
	}
	return v, err
}

func (s *Service) versionDetail(ctx context.Context, q *db.Queries, v db.PromptVersion) (contracts.PromptVersionView, error) {
	blob, err := q.GetPromptBlob(ctx, v.Sha256)
	if err != nil {
		return contracts.PromptVersionView{}, err
	}
	out := contracts.PromptVersionView{
		Key: v.Key, Version: int(v.Version), Status: v.Status, Sha256: v.Sha256, Content: blob.Content,
		Variables: TemplateVariables(blob.Content), CreatedAt: v.CreatedAt, PublishedAt: v.PublishedAt,
	}
	if v.SchemaSha256 != nil {
		schema, err := q.GetPromptBlob(ctx, *v.SchemaSha256)
		if err != nil {
			return out, err
		}
		out.OutputSchema = schema.Content
	}
	return out, nil
}

func (s *Service) ListPrompts(ctx context.Context) ([]contracts.PromptTemplateView, error) {
	out := []contracts.PromptTemplateView{}
	err := s.read(ctx, func(q *db.Queries) error {
		ts, err := q.ListPromptTemplates(ctx)
		if err != nil {
			return err
		}
		for _, t := range ts {
			v, err := s.promptView(ctx, q, t)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		return nil
	})
	return out, err
}

func (s *Service) GetPrompt(ctx context.Context, key string) (contracts.PromptDetail, error) {
	var d contracts.PromptDetail
	err := s.read(ctx, func(q *db.Queries) error {
		t, err := notFound(q.GetPromptTemplate(ctx, key))
		if err != nil {
			return err
		}
		if d.PromptTemplateView, err = s.promptView(ctx, q, t); err != nil {
			return err
		}
		versions, err := q.ListPromptVersions(ctx, key)
		if err != nil {
			return err
		}
		d.Versions = []contracts.PromptVersionView{}
		for _, v := range versions {
			pv, err := s.versionDetail(ctx, q, v)
			if err != nil {
				return err
			}
			d.Versions = append(d.Versions, pv)
		}
		return nil
	})
	return d, err
}

// storeBlobs saves the text and, if any, the output schema, returning their
// hashes. A schema has to be a JSON object.
func (s *Service) storeBlobs(ctx context.Context, q *db.Queries, key string, version int, content, schema string) (string, *string, error) {
	if trimmed(content) == "" {
		return "", nil, invalidf("content is required")
	}
	sha := Hash(content)
	if err := q.UpsertPromptBlob(ctx, db.UpsertPromptBlobParams{Sha256: sha, Name: fmt.Sprintf("%s@%d", key, version), Content: content}); err != nil {
		return "", nil, err
	}
	if trimmed(schema) == "" {
		return sha, nil, nil
	}
	if _, err := jsonObject(json.RawMessage(schema), "output_schema"); err != nil {
		return "", nil, err
	}
	ssha := Hash(schema)
	err := q.UpsertPromptBlob(ctx, db.UpsertPromptBlobParams{Sha256: ssha, Name: fmt.Sprintf("%s@%d.schema", key, version), Content: schema})
	return sha, &ssha, err
}

func (s *Service) CreatePrompt(ctx context.Context, req contracts.CreatePromptRequest) (contracts.PromptDetail, error) {
	if !keyRE.MatchString(req.Key) {
		return contracts.PromptDetail{}, invalidf("key is lowercase letters, digits, - and _ (up to 64)")
	}
	name, role := trimmed(req.Name), trimmed(req.Role)
	if name == "" || role == "" {
		return contracts.PromptDetail{}, invalidf("name and role are required")
	}
	if err := s.authorize(ctx, ActionEditPrompt, ""); err != nil {
		return contracts.PromptDetail{}, err
	}
	now := s.now()
	err := s.tx(ctx, func(q *db.Queries) error {
		if err := q.InsertPromptTemplate(ctx, db.InsertPromptTemplateParams{Key: req.Key, Name: name, Role: role, CreatedAt: now}); err != nil {
			return mapUnique(err)
		}
		sha, ssha, err := s.storeBlobs(ctx, q, req.Key, 1, req.Content, req.OutputSchema)
		if err != nil {
			return err
		}
		return q.InsertPromptVersion(ctx, db.InsertPromptVersionParams{
			Key: req.Key, Version: 1, Status: contracts.VersionDraft, Sha256: sha, SchemaSha256: ssha, CreatedAt: now,
		})
	})
	if err != nil {
		return contracts.PromptDetail{}, err
	}
	return s.GetPrompt(ctx, req.Key)
}

// SavePromptDraft replaces the draft of a prompt, creating it as the next
// version when there is none.
func (s *Service) SavePromptDraft(ctx context.Context, key string, req contracts.SavePromptDraftRequest) (contracts.PromptVersionView, error) {
	return s.writePromptDraft(ctx, key, req.Content, req.OutputSchema, false, 0)
}

// DuplicatePromptVersion copies a version into a new draft; it refuses when a
// draft exists.
func (s *Service) DuplicatePromptVersion(ctx context.Context, key string, version int) (contracts.PromptVersionView, error) {
	return s.writePromptDraft(ctx, key, "", "", true, version)
}

func (s *Service) writePromptDraft(ctx context.Context, key string, content, schema string, duplicate bool, from int) (contracts.PromptVersionView, error) {
	if err := s.authorize(ctx, ActionEditPrompt, ""); err != nil {
		return contracts.PromptVersionView{}, err
	}
	var out contracts.PromptVersionView
	err := s.tx(ctx, func(q *db.Queries) error {
		if _, err := notFound(q.GetPromptTemplateForUpdate(ctx, key)); err != nil {
			return err
		}
		draft, derr := q.GetDraftPromptVersion(ctx, key)
		if derr != nil && !store.IsNoRows(derr) {
			return derr
		}
		hasDraft := derr == nil
		if duplicate {
			if hasDraft {
				return conflictf("the prompt already has a draft (version %d)", draft.Version)
			}
			src, err := notFound(q.GetPromptVersion(ctx, db.GetPromptVersionParams{Key: key, Version: int32(from)}))
			if err != nil {
				return err
			}
			sv, err := s.versionDetail(ctx, q, src)
			if err != nil {
				return err
			}
			content, schema = sv.Content, sv.OutputSchema
		}
		n := int(draft.Version)
		if !hasDraft {
			last, err := q.LatestPromptVersionNumber(ctx, key)
			if err != nil {
				return err
			}
			n = int(last) + 1
		}
		sha, ssha, err := s.storeBlobs(ctx, q, key, n, content, schema)
		if err != nil {
			return err
		}
		if hasDraft {
			err = q.UpdatePromptDraft(ctx, db.UpdatePromptDraftParams{Key: key, Version: draft.Version, Sha256: sha, SchemaSha256: ssha})
		} else {
			draft = db.PromptVersion{Key: key, Version: int32(n), Status: contracts.VersionDraft, Sha256: sha, SchemaSha256: ssha, CreatedAt: s.now()}
			err = mapUnique(q.InsertPromptVersion(ctx, db.InsertPromptVersionParams{
				Key: key, Version: draft.Version, Status: draft.Status, Sha256: sha, SchemaSha256: ssha, CreatedAt: draft.CreatedAt,
			}))
		}
		if err != nil {
			return err
		}
		draft.Sha256, draft.SchemaSha256 = sha, ssha
		out, err = s.versionDetail(ctx, q, draft)
		return err
	})
	return out, err
}

// PublishPrompt makes the draft immutable. Its text may only use the known
// variables, so a typo is caught here and not in the middle of a run.
func (s *Service) PublishPrompt(ctx context.Context, key string) (contracts.PromptVersionView, error) {
	if err := s.authorize(ctx, ActionEditPrompt, ""); err != nil {
		return contracts.PromptVersionView{}, err
	}
	var out contracts.PromptVersionView
	err := s.tx(ctx, func(q *db.Queries) error {
		if _, err := notFound(q.GetPromptTemplateForUpdate(ctx, key)); err != nil {
			return err
		}
		draft, err := q.GetDraftPromptVersion(ctx, key)
		if store.IsNoRows(err) {
			return conflictf("the prompt has no draft to publish")
		}
		if err != nil {
			return err
		}
		view, err := s.versionDetail(ctx, q, draft)
		if err != nil {
			return err
		}
		if unknown := UnknownVariables(view.Content); len(unknown) > 0 {
			return invalidf("unknown variables in the prompt: %v", unknown)
		}
		now := s.now()
		if err := q.PublishPromptVersion(ctx, db.PublishPromptVersionParams{Key: key, Version: draft.Version, PublishedAt: &now}); err != nil {
			return err
		}
		view.Status, view.PublishedAt = contracts.VersionPublished, &now
		out = view
		s.log.Info("prompt published", "prompt", key, "version", draft.Version, "sha256", draft.Sha256)
		return nil
	})
	return out, err
}

// RenderedPrompt is a prompt ready for the agent, with the hash of the
// template that produced it so the run can record what the agent received.
type RenderedPrompt struct {
	Text    string
	Sha256  string
	Missing []string
}

// RenderRef renders "key@version". Only published versions can run; with
// allowDraft (the editor preview) drafts render too.
func (s *Service) RenderRef(ctx context.Context, ref string, vars map[string]string, allowDraft bool) (RenderedPrompt, error) {
	key, version, err := workflow.ParsePromptRef(ref)
	if err != nil {
		return RenderedPrompt{}, invalidf("%v", err)
	}
	var out RenderedPrompt
	err = s.read(ctx, func(q *db.Queries) error {
		v, err := notFound(q.GetPromptVersion(ctx, db.GetPromptVersionParams{Key: key, Version: int32(version)}))
		if err != nil {
			return err
		}
		if v.Status != contracts.VersionPublished && !allowDraft {
			return invalidf("prompt %s is not published", ref)
		}
		blob, err := q.GetPromptBlob(ctx, v.Sha256)
		if err != nil {
			return err
		}
		out.Sha256 = v.Sha256
		out.Text, out.Missing = Render(blob.Content, vars)
		return nil
	})
	return out, err
}

// PreviewPrompt renders a version of the editor with sample values.
func (s *Service) PreviewPrompt(ctx context.Context, key string, version int, req contracts.RenderPromptRequest) (contracts.RenderPromptResponse, error) {
	r, err := s.RenderRef(ctx, fmt.Sprintf("%s@%d", key, version), req.Variables, true)
	if err != nil {
		return contracts.RenderPromptResponse{}, err
	}
	if r.Missing == nil {
		r.Missing = []string{}
	}
	return contracts.RenderPromptResponse{Text: r.Text, Sha256: r.Sha256, Missing: r.Missing}, nil
}
