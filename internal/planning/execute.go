package planning

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"dor/internal/circuit"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// Tasks creates and reads the development tasks that implement approved
// plans. The circuit implements it.
type Tasks interface {
	Create(ctx context.Context, req contracts.CreateTaskRequest) (contracts.TaskView, error)
	Get(ctx context.Context, id string) (contracts.TaskView, error)
}

// SetTasks enables Execute. Call it before serving.
func (s *Service) SetTasks(t Tasks) { s.tasks = t }

// Execute starts the implementation of the approved plan: a development task
// whose spec is that plan, run by an agent on a runner that can run model.
// A task that ended blocked may be executed again (new branch); one that
// is running or delivered may not.
func (s *Service) Execute(ctx context.Context, ideaID string, req contracts.ExecuteRequest) (contracts.TaskView, error) {
	if s.tasks == nil {
		return contracts.TaskView{}, conflictf("task execution is not enabled")
	}
	var task contracts.TaskView
	err := s.tx(ctx, func(q *db.Queries) error {
		idea, err := lockIdea(ctx, q, ideaID)
		if err != nil {
			return err
		}
		if idea.Status != contracts.IdeaApproved || idea.ApprovedPlanVersion == nil {
			return conflictf("only an approved plan can be executed")
		}
		repoPath := strings.TrimSpace(req.RepoPath)
		if repoPath == "" {
			repoPath = idea.RepoPath
		}
		if repoPath == "" {
			return invalidf("repo_path is required: the idea has none")
		}
		if !filepath.IsAbs(repoPath) {
			return invalidf("repo_path must be an absolute path on the runner")
		}
		model := req.Model
		if model == "" {
			model = idea.Model
		}
		if err := s.checkModel(model); err != nil {
			return err
		}
		if err := s.checkRunnable(ctx, q, contracts.CapabilityImplement, model); err != nil {
			return err
		}
		if idea.ExecutionTaskID != "" {
			prev, err := s.tasks.Get(ctx, idea.ExecutionTaskID)
			if err == nil && !strings.HasPrefix(prev.Status, "BLOCKED") {
				return conflictf("the plan is already being executed (task %s, %s)", prev.ID, prev.Status)
			}
			if err != nil && !errors.Is(err, circuit.ErrNotFound) {
				return err
			}
		}
		plan, err := q.GetPlanVersion(ctx, db.GetPlanVersionParams{IdeaID: ideaID, Version: *idea.ApprovedPlanVersion})
		if err != nil {
			if store.IsNoRows(err) {
				return conflictf("the approved plan version is missing")
			}
			return err
		}
		baseRef := idea.Branch
		if baseRef == "" {
			baseRef = "HEAD"
		}
		task, err = s.tasks.Create(ctx, contracts.CreateTaskRequest{
			RepoPath: repoPath,
			BaseRef:  baseRef,
			Spec:     plan.PlanMd,
			Model:    model,
			IdeaID:   ideaID,
		})
		if errors.Is(err, circuit.ErrInvalid) {
			return invalidf("%v", err)
		}
		if err != nil {
			return err
		}
		if idea.RepoPath == "" {
			if err := q.SetIdeaRepoPath(ctx, db.SetIdeaRepoPathParams{ID: ideaID, RepoPath: repoPath}); err != nil {
				return err
			}
		}
		return q.SetIdeaExecution(ctx, db.SetIdeaExecutionParams{ID: ideaID, ExecutionTaskID: task.ID, ExecutionModel: model, UpdatedAt: s.now()})
	})
	return task, err
}
