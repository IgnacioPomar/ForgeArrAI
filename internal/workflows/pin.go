package workflows

import (
	"context"
	"fmt"
	"slices"

	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// resumeSuffix names the prompt that resumes the session of an agent step
// with feedback: "<key>-fix" for the step prompt "<key>@<version>".
const resumeSuffix = "-fix"

// PinStoryWorkflow resolves the flow an idea runs (idea > closest notebook >
// global default) and pins it for a task: the latest published version with
// the text of every prompt its agent steps use, and of the latest published
// "<key>-fix" prompt that resumes them with feedback, when there is one.
func (s *Service) PinStoryWorkflow(ctx context.Context, ideaID string) (contracts.FlowRef, error) {
	var ref contracts.FlowRef
	err := s.read(ctx, func(q *db.Queries) error {
		idea, err := notFound(q.GetStory(ctx, ideaID))
		if err != nil {
			return err
		}
		res, err := resolve(ctx, q, idea.WorkflowID, idea.SpaceID)
		if err != nil {
			return err
		}
		if !res.Runnable {
			return fmt.Errorf("%w: %s", ErrNotRunnable, res.NotRunnableReason)
		}
		v, err := q.GetWorkflowVersion(ctx, db.GetWorkflowVersionParams{WorkflowID: res.FlowID, Version: int32(res.Version)})
		if err != nil {
			return err
		}
		def, err := workflowdef.Parse(v.DefinitionJson)
		if err == nil {
			err = workflowdef.Validate(def)
		}
		if err != nil {
			return conflictf("flow %s@%d does not validate: %v", res.Name, res.Version, err)
		}
		ref = contracts.FlowRef{FlowID: res.FlowID, Name: res.Name, Version: res.Version, Definition: v.DefinitionJson}
		pinned := map[string]bool{}
		for _, st := range slices.Concat(def.StageSteps(workflowdef.StageUnit), def.StageSteps(workflowdef.StageFinal)) {
			if st.Kind != workflowdef.KindAgent || pinned[st.Prompt] {
				continue
			}
			pinned[st.Prompt] = true
			p, err := pinPrompt(ctx, q, st.Prompt)
			if err != nil {
				return err
			}
			ref.Prompts = append(ref.Prompts, p)
			key, _, _ := workflowdef.ParseSkillRef(st.Prompt)
			resume, ok, err := latestPublished(ctx, q, key+resumeSuffix)
			if err != nil {
				return err
			}
			if ok {
				resume.ResumeOf = st.Prompt
				ref.Prompts = append(ref.Prompts, resume)
			}
		}
		return nil
	})
	return ref, err
}

// PinSkill pins the published prompt version ref (key@version), such as
// the prompt of an agent role of the platform (registry.ConflictResolver).
func (s *Service) PinSkill(ctx context.Context, ref string) (contracts.PinnedPrompt, error) {
	var p contracts.PinnedPrompt
	err := s.read(ctx, func(q *db.Queries) error {
		var err error
		p, err = pinPrompt(ctx, q, ref)
		return err
	})
	return p, err
}

// pinPrompt loads a published prompt version.
func pinPrompt(ctx context.Context, q *db.Queries, ref string) (contracts.PinnedPrompt, error) {
	key, version, err := workflowdef.ParseSkillRef(ref)
	if err != nil {
		return contracts.PinnedPrompt{}, conflictf("%v", err)
	}
	v, err := q.GetSkillVersion(ctx, db.GetSkillVersionParams{Key: key, Version: int32(version)})
	if store.IsNoRows(err) {
		return contracts.PinnedPrompt{}, conflictf("prompt %s does not exist", ref)
	}
	if err != nil {
		return contracts.PinnedPrompt{}, err
	}
	if v.Status != contracts.VersionPublished {
		return contracts.PinnedPrompt{}, conflictf("prompt %s is not published", ref)
	}
	blob, err := q.GetSkillBlob(ctx, v.Sha256)
	if err != nil {
		return contracts.PinnedPrompt{}, err
	}
	return contracts.PinnedPrompt{Ref: ref, Sha256: v.Sha256, Content: blob.Content}, nil
}

// latestPublished pins the latest published version of a prompt, if any.
func latestPublished(ctx context.Context, q *db.Queries, key string) (contracts.PinnedPrompt, bool, error) {
	versions, err := q.ListSkillVersions(ctx, key)
	if err != nil {
		return contracts.PinnedPrompt{}, false, err
	}
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].Status == contracts.VersionPublished {
			p, err := pinPrompt(ctx, q, fmt.Sprintf("%s@%d", key, versions[i].Version))
			return p, err == nil, err
		}
	}
	return contracts.PinnedPrompt{}, false, nil
}
