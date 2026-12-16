// Package planning implements the "idea → plan → adversarial review"
// phase: ideas in Markdown with immutable versions, planner rounds run by a
// runner in plan mode, questions and answers, optional reviews by another
// provider with triaged findings, and approval of a concrete plan version.
// PostgreSQL holds every state; transitions are deterministic and the
// service never runs agents.
package planning

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"dor/internal/space"
	"dor/internal/store"
	"dor/internal/store/db"
	"dor/internal/work"
	"dor/pkg/contracts"
)

var (
	ErrNotFound = errors.New("planning: not found")
	ErrInvalid  = errors.New("planning: invalid request")
	ErrConflict = errors.New("planning: conflict")
	// ErrFlowNotRunnable: the flow of the idea resolves to a version new tasks
	// cannot pin (schema v2). The API answers 422.
	ErrFlowNotRunnable = errors.New("planning: flow not runnable")
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// runnerOnlineWindow is how recently a runner must have polled to count as online.
const runnerOnlineWindow = time.Minute

// Config holds the server-side policy: allowed models and limits per run.
type Config struct {
	PlanModels         []string
	DefaultModel       string
	ReviewModels       []string // "" means the reviewer CLI default
	DefaultReviewModel string
	DefaultMaxRounds   int
	DefaultRoundMode   string
	MaxBudgetUSD       float64
	PlanTimeout        time.Duration
	ReviewTimeout      time.Duration
	// ElaborateModels are the models allowed to elaborate a story, per tool
	// (contracts.ChatTools): claude takes PlanModels and codex ReviewModels
	// unless set. "" is the CLI default. DefaultElaborateModel is the one a
	// claude conversation starts with (a Sonnet when allowed, to keep turns
	// cheap); codex starts with DefaultReviewModel when allowed.
	ElaborateModels       map[string][]string
	DefaultElaborateModel string
	// ElaborateMaxBudgetUSD and ElaborateTimeout bound one turn.
	ElaborateMaxBudgetUSD float64
	ElaborateTimeout      time.Duration
	ItemMaxAttempts       int
	// HeartbeatGrace is how long an implementation step may go without a
	// heartbeat after its lease expired before its run fails.
	HeartbeatGrace  time.Duration
	DisallowedTools []string
	// ConflictResolverModel is the model of the conflict resolver; empty
	// takes the default of its role in the registry.
	ConflictResolverModel string
	// TaskReporterModel and TaskReportBudgetUSD are the model and the cost cap
	// of each call of the Task reporter; empty and zero take the default of
	// its role in the registry and DefaultTaskReportBudgetUSD.
	TaskReporterModel   string
	TaskReportBudgetUSD float64
	// AuthRequired is only reported to the web UI.
	AuthRequired bool
}

// DefaultConfig is the configuration used when the server sets nothing.
func DefaultConfig() Config {
	return Config{
		PlanModels:            []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5-1", "claude-haiku-5-5"},
		DefaultModel:          "claude-opus-5-5",
		ReviewModels:          []string{""},
		DefaultMaxRounds:      5,
		DefaultRoundMode:      contracts.RoundModeResume,
		MaxBudgetUSD:          10,
		PlanTimeout:           45 * time.Minute,
		ReviewTimeout:         30 * time.Minute,
		ElaborateMaxBudgetUSD: 3,
		ElaborateTimeout:      15 * time.Minute,
		TaskReportBudgetUSD:   0.30,
		ItemMaxAttempts:       2,
		HeartbeatGrace:        5 * time.Minute,
		DisallowedTools:       []string{"Edit", "Write", "NotebookEdit"},
	}
}

type Service struct {
	pool       *pgxpool.Pool
	queue      *work.Queue
	cfg        Config
	clock      func() time.Time
	log        *slog.Logger
	executions Executions
	flows      Flows
}

func New(pool *pgxpool.Pool, queue *work.Queue, cfg Config, clock func() time.Time, log *slog.Logger) *Service {
	def := DefaultConfig()
	if len(cfg.PlanModels) == 0 {
		cfg.PlanModels = def.PlanModels
	}
	if cfg.DefaultModel == "" {
		cfg.DefaultModel = cfg.PlanModels[0]
	}
	if len(cfg.ReviewModels) == 0 {
		cfg.ReviewModels = def.ReviewModels
	}
	if cfg.DefaultMaxRounds <= 0 {
		cfg.DefaultMaxRounds = def.DefaultMaxRounds
	}
	if cfg.DefaultRoundMode == "" {
		cfg.DefaultRoundMode = def.DefaultRoundMode
	}
	if cfg.PlanTimeout <= 0 {
		cfg.PlanTimeout = def.PlanTimeout
	}
	if cfg.ReviewTimeout <= 0 {
		cfg.ReviewTimeout = def.ReviewTimeout
	}
	cfg.ElaborateModels = elaborateModels(cfg)
	if cfg.DefaultElaborateModel == "" {
		cfg.DefaultElaborateModel = defaultElaborateModel(cfg.ElaborateModels[contracts.ChatToolClaude])
	}
	if cfg.ElaborateTimeout <= 0 {
		cfg.ElaborateTimeout = def.ElaborateTimeout
	}
	if cfg.ItemMaxAttempts <= 0 {
		cfg.ItemMaxAttempts = def.ItemMaxAttempts
	}
	if cfg.HeartbeatGrace <= 0 {
		cfg.HeartbeatGrace = def.HeartbeatGrace
	}
	if cfg.DisallowedTools == nil {
		cfg.DisallowedTools = def.DisallowedTools
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{pool: pool, queue: queue, cfg: cfg, clock: clock, log: log}
}

func (s *Service) q() *db.Queries { return db.New(s.pool) }

func (s *Service) tx(ctx context.Context, fn func(q *db.Queries) error) error {
	return store.InTx(ctx, s.pool, fn)
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

// Config returns what the UI needs to offer choices, including which of the
// allowed models an online runner can run right now.
func (s *Service) Config(ctx context.Context) (contracts.PlanningConfigView, error) {
	caps, err := s.onlineCaps(ctx, s.q())
	if err != nil {
		return contracts.PlanningConfigView{}, err
	}
	return contracts.PlanningConfigView{
		PlanModels:               s.cfg.PlanModels,
		DefaultModel:             s.cfg.DefaultModel,
		ReviewModels:             s.cfg.ReviewModels,
		PlanModelsAvailable:      available(s.cfg.PlanModels, contracts.CapabilityPlanClaude, caps),
		ReviewModelsAvailable:    available(s.cfg.ReviewModels, contracts.CapabilityReviewCodex, caps),
		ImplementModelsAvailable: available(s.cfg.PlanModels, contracts.CapabilityImplement, caps),
		DefaultReviewModel:       s.cfg.DefaultReviewModel,
		DefaultMaxRounds:         s.cfg.DefaultMaxRounds,
		DefaultRoundMode:         s.cfg.DefaultRoundMode,
		AuthRequired:             s.cfg.AuthRequired,
		ElaborateModels:          s.cfg.ElaborateModels,
		ElaborateModelsAvailable: s.elaborateAvailable(caps),
		DefaultElaborateModels:   s.defaultElaborateModels(),
	}, nil
}

// onlineCaps is the set of capabilities announced by runners seen in the last
// minute.
func (s *Service) onlineCaps(ctx context.Context, q *db.Queries) (map[string]bool, error) {
	rows, err := q.ListRunners(ctx)
	if err != nil {
		return nil, err
	}
	now, caps := s.now(), map[string]bool{}
	for _, r := range rows {
		if now.Sub(r.LastSeenAt) < runnerOnlineWindow {
			for _, c := range r.Capabilities {
				caps[c] = true
			}
		}
	}
	return caps, nil
}

// available keeps the models some online runner can run with base.
func available(models []string, base string, caps map[string]bool) []string {
	out := []string{}
	for _, m := range models {
		if caps[contracts.ModelCapability(base, m)] {
			out = append(out, m)
		}
	}
	return out
}

// checkRunnable rejects a model no online runner can run: the work would sit
// in the queue unclaimed.
func (s *Service) checkRunnable(ctx context.Context, q *db.Queries, base, model string) error {
	caps, err := s.onlineCaps(ctx, q)
	if err != nil {
		return err
	}
	if !caps[contracts.ModelCapability(base, model)] {
		if model == "" {
			model = "(default)"
		}
		return conflictf("no online runner offers model %q (%s)", model, base)
	}
	return nil
}

// checkRunnableAll rejects a set of models that no single online runner can
// run: the units of a task after the first run on the runner that owns its
// worktree, which must offer every model of the task and the enforcement
// capabilities (budget_cap, disallow_tools, effort) its selections require.
func (s *Service) checkRunnableAll(ctx context.Context, q *db.Queries, base string, models, required []string) error {
	if len(models) < 2 && len(required) == 0 {
		return nil
	}
	rows, err := q.ListRunners(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	for _, r := range rows {
		if now.Sub(r.LastSeenAt) >= runnerOnlineWindow {
			continue
		}
		all := true
		for _, m := range models {
			all = all && slices.Contains(r.Capabilities, contracts.ModelCapability(base, m))
		}
		for _, c := range required {
			all = all && slices.Contains(r.Capabilities, c)
		}
		if all {
			return nil
		}
	}
	if len(required) > 0 {
		return conflictf("no online runner offers the models (%s: %s) with the capabilities the policy requires (%s)", base, strings.Join(models, ", "), strings.Join(required, ", "))
	}
	return conflictf("no online runner offers every model of the units (%s): %s", base, strings.Join(models, ", "))
}

func (s *Service) checkModel(model string) error {
	if !slices.Contains(s.cfg.PlanModels, model) {
		return invalidf("model %q is not allowed (allowed: %s)", model, strings.Join(s.cfg.PlanModels, ", "))
	}
	return nil
}

func (s *Service) checkReviewModel(model string) error {
	if !slices.Contains(s.cfg.ReviewModels, model) {
		return invalidf("review model %q is not allowed", model)
	}
	return nil
}

func checkMode(mode string) error {
	if mode != contracts.RoundModeResume && mode != contracts.RoundModeStateless {
		return invalidf("round mode must be %q or %q", contracts.RoundModeResume, contracts.RoundModeStateless)
	}
	return nil
}

func checkMaxRounds(n int) error {
	if n < 1 || n > 50 {
		return invalidf("max_rounds must be between 1 and 50")
	}
	return nil
}

// CreateStory stores an idea and its first version.
func (s *Service) CreateStory(ctx context.Context, req contracts.CreateStoryRequest) (contracts.StoryView, error) {
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return contracts.StoryView{}, invalidf("body_md is required")
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimLeft(strings.SplitN(body, "\n", 2)[0], "# ")
	}
	if len(title) > 200 {
		title = title[:200]
	}
	if req.Model == "" {
		req.Model = s.cfg.DefaultModel
	}
	if req.ReviewModel == "" {
		req.ReviewModel = s.cfg.DefaultReviewModel
	}
	if req.RoundMode == "" {
		req.RoundMode = s.cfg.DefaultRoundMode
	}
	if req.MaxRounds == 0 {
		req.MaxRounds = s.cfg.DefaultMaxRounds
	}
	if err := errors.Join(s.checkModel(req.Model), s.checkReviewModel(req.ReviewModel), checkMode(req.RoundMode), checkMaxRounds(req.MaxRounds)); err != nil {
		return contracts.StoryView{}, err
	}
	req.RepoPath = strings.TrimSpace(req.RepoPath)
	if req.RepoPath != "" && !filepath.IsAbs(req.RepoPath) {
		return contracts.StoryView{}, invalidf("repo_path must be an absolute path on the runner")
	}
	if req.SpaceID == "" {
		req.SpaceID = space.PersonalID
	}

	id := newID("I")
	now := s.now()
	err := s.tx(ctx, func(q *db.Queries) error {
		if err := checkSpace(ctx, q, req.SpaceID); err != nil {
			return err
		}
		if err := q.InsertStory(ctx, db.InsertStoryParams{
			ID: id, Title: title, Status: contracts.StoryDraft, RepoPath: req.RepoPath, Branch: strings.TrimSpace(req.Branch),
			Model: req.Model, ReviewModel: req.ReviewModel, RoundMode: req.RoundMode, MaxRounds: int32(req.MaxRounds), SpaceID: req.SpaceID, Now: now,
		}); err != nil {
			return err
		}
		return q.InsertStoryVersion(ctx, db.InsertStoryVersionParams{StoryID: id, Version: 1, BodyMd: body, CreatedAt: now})
	})
	if err != nil {
		return contracts.StoryView{}, err
	}
	return s.GetStory(ctx, id)
}

// UpdateStory changes the settings used by the next runs.
func (s *Service) UpdateStory(ctx context.Context, id string, req contracts.UpdateStoryRequest) (contracts.StoryView, error) {
	err := s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, id)
		if err != nil {
			return err
		}
		if story.Status == contracts.StoryCancelled {
			return conflictf("the idea is cancelled")
		}
		if (story.Status == contracts.StoryApproved || implementationStatus(story.Status)) && (req.Model != nil || req.RoundMode != nil || req.MaxRounds != nil) {
			return conflictf("the idea is approved")
		}
		p := storyParams(story)
		if req.Title != nil {
			if strings.TrimSpace(*req.Title) == "" {
				return invalidf("title cannot be empty")
			}
			p.Title = strings.TrimSpace(*req.Title)
		}
		if req.Model != nil {
			if err := s.checkModel(*req.Model); err != nil {
				return err
			}
			p.Model = *req.Model
		}
		if req.ReviewModel != nil {
			if err := s.checkReviewModel(*req.ReviewModel); err != nil {
				return err
			}
			p.ReviewModel = *req.ReviewModel
		}
		if req.RoundMode != nil {
			if err := checkMode(*req.RoundMode); err != nil {
				return err
			}
			p.RoundMode = *req.RoundMode
		}
		if req.MaxRounds != nil {
			if err := checkMaxRounds(*req.MaxRounds); err != nil {
				return err
			}
			p.MaxRounds = int32(*req.MaxRounds)
			// Raising the limit unblocks an idea stopped at it.
			if story.Status == contracts.StoryRoundLimit {
				if latest, err := q.LatestPlanVersion(ctx, id); err == nil && latest.Version < p.MaxRounds {
					p.Status, p.StatusReason = contracts.StoryAwaitingAnswers, ""
				}
			}
		}
		if req.SpaceID != nil && *req.SpaceID != story.SpaceID {
			if err := checkSpace(ctx, q, *req.SpaceID); err != nil {
				return err
			}
			if err := q.SetStorySpace(ctx, db.SetStorySpaceParams{ID: id, SpaceID: *req.SpaceID, UpdatedAt: s.now()}); err != nil {
				return err
			}
		}
		p.UpdatedAt = s.now()
		return q.UpdateStory(ctx, p)
	})
	if err != nil {
		return contracts.StoryView{}, err
	}
	return s.GetStory(ctx, id)
}

// AddVersion stores a new immutable version of the idea text; the next
// round plans from it.
func (s *Service) AddVersion(ctx context.Context, id string, req contracts.NewStoryVersionRequest) (contracts.StoryView, error) {
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return contracts.StoryView{}, invalidf("body_md is required")
	}
	err := s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, id)
		if err != nil {
			return err
		}
		if err := checkOpen(story); err != nil {
			return err
		}
		if turn, err := q.HasActiveChatTurn(ctx, id); err != nil {
			return err
		} else if turn {
			return conflictf("a turn of the elaboration conversation is still running: wait for it or cancel it")
		}
		_, err = s.addVersion(ctx, q, story, body)
		return err
	})
	if err != nil {
		return contracts.StoryView{}, err
	}
	return s.GetStory(ctx, id)
}

// addVersion stores body as the next version of a locked, open idea and
// returns the current version afterwards; a text equal to the current one
// stores nothing.
func (s *Service) addVersion(ctx context.Context, q *db.Queries, story db.Story, body string) (int32, error) {
	current, err := q.GetStoryVersion(ctx, db.GetStoryVersionParams{StoryID: story.ID, Version: story.CurrentVersion})
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(current.BodyMd) == strings.TrimSpace(body) {
		return story.CurrentVersion, nil // nothing changed
	}
	now := s.now()
	p := storyParams(story)
	p.CurrentVersion++
	p.UpdatedAt = now
	if err := q.InsertStoryVersion(ctx, db.InsertStoryVersionParams{StoryID: story.ID, Version: p.CurrentVersion, BodyMd: body, CreatedAt: now}); err != nil {
		return 0, err
	}
	return p.CurrentVersion, q.UpdateStory(ctx, p)
}

// CancelStory drops an idea that is not going to be pursued. The history is
// kept; the idea becomes read-only. An active run must be cancelled first.
func (s *Service) CancelStory(ctx context.Context, id string) (contracts.StoryView, error) {
	err := s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, id)
		if err != nil {
			return err
		}
		if err := checkOpen(story); err != nil {
			return err
		}
		if err := checkNoActiveRun(ctx, q, id); err != nil {
			return err
		}
		p := storyParams(story)
		p.Status, p.StatusReason, p.UpdatedAt = contracts.StoryCancelled, "", s.now()
		if err := q.UpdateStory(ctx, p); err != nil {
			return err
		}
		// A task waiting for the new plan of the idea will not get one.
		return s.stopAwaitingExecution(ctx, story)
	})
	if err != nil {
		return contracts.StoryView{}, err
	}
	return s.GetStory(ctx, id)
}

// DeleteStory removes a DRAFT or CANCELLED idea with everything it owns.
func (s *Service) DeleteStory(ctx context.Context, id string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		story, err := lockStory(ctx, q, id)
		if err != nil {
			return err
		}
		if story.Status != contracts.StoryDraft && story.Status != contracts.StoryCancelled {
			return conflictf("only DRAFT or CANCELLED ideas can be deleted (the idea is %s)", story.Status)
		}
		if err := checkNoActiveRun(ctx, q, id); err != nil {
			return err
		}
		items, err := q.ListWorkItemIDsByStory(ctx, id)
		if err != nil {
			return err
		}
		steps := []func() error{
			func() error { return q.DeleteTaskSelectionEventsByStory(ctx, id) },
			func() error { return q.DeleteTaskSelectionsByStory(ctx, id) },
			func() error { return q.DeleteFindingsByStory(ctx, id) },
			func() error { return q.DeleteReviewsByStory(ctx, id) },
			func() error { return q.DeleteAnswersByStory(ctx, id) },
			func() error { return q.DeleteNotesByStory(ctx, id) },
			func() error { return q.DeleteQuestionsByStory(ctx, id) },
			func() error { return q.DeletePlanVersionsByStory(ctx, id) },
			func() error { return q.DeleteRunEventsByStory(ctx, id) },
			func() error { return q.DeleteLLMCallsByStory(ctx, id) },
			func() error { return q.DeleteCommandRunsByStory(ctx, id) },
			func() error { return q.DeleteStepAttemptsByStory(ctx, id) },
			func() error { return q.DeleteReportsByStory(ctx, id) },
			func() error { return q.DeleteStoryChatByStory(ctx, id) },
			func() error { return q.DeleteRunsByStory(ctx, id) },
			func() error { return q.DeleteWorkResults(ctx, items) },
			func() error { return q.DeleteWorkItems(ctx, items) },
			func() error { return q.DeleteStoryVersionsByStory(ctx, id) },
			func() error { return q.DeleteStory(ctx, id) },
		}
		for _, step := range steps {
			if err := step(); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListStories returns the ideas selected by f, most recently updated first.
func (s *Service) ListStories(ctx context.Context, f contracts.StoryFilter) ([]contracts.StorySummary, error) {
	var out []contracts.StorySummary
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		stories, err := q.ListStories(ctx, db.ListStoriesParams{IncludeArchived: f.IncludeArchived, Statuses: nonNil(f.Statuses)})
		if err != nil {
			return err
		}
		out, err = s.summaries(ctx, q, stories)
		return err
	})
	return out, err
}

// ListArchivedStories returns one page of the archived ideas of the given
// notebooks, most recently archived first, with the number of matches.
func (s *Service) ListArchivedStories(ctx context.Context, spaceIDs []string, limit, offset int) (contracts.StoryPage, error) {
	page := contracts.StoryPage{Items: []contracts.StorySummary{}}
	err := store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		ids := nonNil(spaceIDs)
		total, err := q.CountArchivedStories(ctx, ids)
		if err != nil {
			return err
		}
		stories, err := q.ListArchivedStories(ctx, db.ListArchivedStoriesParams{SpaceIds: ids, Lim: int32(limit), Off: int32(offset)})
		if err != nil {
			return err
		}
		page.Total = int(total)
		page.Items, err = s.summaries(ctx, q, stories)
		return err
	})
	return page, err
}

// summaries builds the list entries of the given ideas.
func (s *Service) summaries(ctx context.Context, q *db.Queries, stories []db.Story) ([]contracts.StorySummary, error) {
	out := make([]contracts.StorySummary, 0, len(stories))
	for _, story := range stories {
		runs, err := q.ListRunsByStory(ctx, story.ID)
		if err != nil {
			return nil, err
		}
		latest := 0
		if p, err := q.LatestPlanVersion(ctx, story.ID); err == nil {
			latest = int(p.Version)
		}
		out = append(out, s.summary(ctx, story, runs, latest))
	}
	return out, nil
}

func (s *Service) summary(ctx context.Context, story db.Story, runs []db.Run, round int) contracts.StorySummary {
	sum := contracts.StorySummary{
		ID: story.ID, Title: story.Title, Status: story.Status, StatusReason: story.StatusReason,
		Round: round, MaxRounds: int(story.MaxRounds), Model: story.Model, RepoPath: story.RepoPath, SpaceID: story.SpaceID,
		ArchivedAt: story.ArchivedAt, Archived: story.ArchivedAt != nil, LastRunID: story.LastRunID,
		CreatedAt: story.CreatedAt, UpdatedAt: story.UpdatedAt,
	}
	for _, r := range runs {
		if r.CostUsd != nil {
			sum.TotalCostUSD += *r.CostUsd
		}
		if r.Status == contracts.RunQueued || r.Status == contracts.RunRunning {
			v := s.runSummary(ctx, r)
			sum.ActiveRun = &v
		}
	}
	return sum
}

// GetStory returns the idea with its versions, plans, questions, runs and
// reviews.
func (s *Service) GetStory(ctx context.Context, id string) (view contracts.StoryView, err error) {
	err = store.Snapshot(ctx, s.pool, func(q *db.Queries) error {
		view, err = s.storyView(ctx, q, id)
		return err
	})
	return view, err
}

func (s *Service) storyView(ctx context.Context, q *db.Queries, id string) (contracts.StoryView, error) {
	story, err := q.GetStory(ctx, id)
	if store.IsNoRows(err) {
		return contracts.StoryView{}, ErrNotFound
	}
	if err != nil {
		return contracts.StoryView{}, err
	}
	versions, err := q.ListStoryVersions(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}
	plans, err := q.ListPlanVersions(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}
	questions, err := q.ListQuestions(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}
	answers, err := q.ListAnswers(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}
	notes, err := q.ListNotes(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}
	runs, err := q.ListRunsByStory(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}
	reviews, err := q.ListReviews(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}
	findings, err := q.ListFindings(ctx, id)
	if err != nil {
		return contracts.StoryView{}, err
	}

	latest := 0
	if len(plans) > 0 {
		latest = int(plans[len(plans)-1].Version)
	}
	view := contracts.StoryView{
		StorySummary:   s.summary(ctx, story, runs, latest),
		Branch:         story.Branch,
		BaseCommit:     story.BaseCommit,
		BranchHead:     story.BranchHead,
		Stale:          story.BaseCommit != "" && story.BranchHead != "" && story.BaseCommit != story.BranchHead,
		ReviewModel:    story.ReviewModel,
		RoundMode:      story.RoundMode,
		SessionID:      story.SessionID,
		CurrentVersion: int(story.CurrentVersion),
		ApprovedAt:     story.ApprovedAt,
		ExecutionID:    story.ExecutionID,
		ExecutionModel: story.ExecutionModel,
		Questions:      questionViews(questions, answers, latest),
	}
	if story.ApprovedPlanVersion != nil {
		n := int(*story.ApprovedPlanVersion)
		view.ApprovedPlanVersion = &n
	}
	for _, v := range versions {
		view.Versions = append(view.Versions, contracts.StoryVersionView{Version: int(v.Version), Body: v.BodyMd, CreatedAt: v.CreatedAt})
	}
	view.Notes = []contracts.NoteView{}
	for _, n := range notes {
		nv := contracts.NoteView{ID: n.ID, Round: int(n.Round), Text: n.Text, CreatedAt: n.CreatedAt}
		if n.UsedInRound != nil {
			r := int(*n.UsedInRound)
			nv.UsedInRound = &r
		}
		view.Notes = append(view.Notes, nv)
	}
	view.Plans = []contracts.PlanVersionView{}
	for _, p := range plans {
		view.Plans = append(view.Plans, planView(db.GetPlanVersionRow(p)))
	}
	view.Runs = []contracts.RunSummary{}
	runByID := map[string]db.Run{}
	for _, r := range runs {
		runByID[r.ID] = r
		view.Runs = append(view.Runs, s.runSummary(ctx, r))
	}
	// Where each plan read the code, and whether it moved since the plan before.
	prev := ""
	for i := range view.Plans {
		base := runByID[view.Plans[i].RunID].BaseCommit
		view.Plans[i].BaseCommit = base
		view.Plans[i].BaseChanged = prev != "" && base != "" && base != prev
		if base != "" {
			prev = base
		}
	}
	view.Reviews = reviewViews(runs, reviews, findings)
	if view.Cleanup, err = cleanupState(ctx, q, id); err != nil {
		return contracts.StoryView{}, err
	}
	return view, nil
}

func planView(p db.GetPlanVersionRow) contracts.PlanVersionView {
	v := contracts.PlanVersionView{
		Version: int(p.Version), RunID: p.RunID, StoryVersion: int(p.StoryVersion), Status: p.Status,
		ForcedReady: p.ForcedReady, Summary: p.Summary, PlanMarkdown: p.PlanMd, ProposedTitle: p.ProposedTitle,
		ProposedBranch: p.ProposedBranch, ProposedRisk: p.ProposedRisk, Tasks: planTasks(p.Tasks), SplitSuggestions: planSplits(p.SplitSuggestions), CreatedAt: p.CreatedAt,
	}
	_ = json.Unmarshal(p.Assumptions, &v.Assumptions)
	if v.Assumptions == nil {
		v.Assumptions = []string{}
	}
	return v
}

// reviewViews lists every review run, including those still running or
// failed, with the findings of the finished ones.
func reviewViews(runs []db.Run, reviews []db.Review, findings []db.Finding) []contracts.ReviewView {
	byRun := map[string]db.Review{}
	for _, r := range reviews {
		byRun[r.RunID] = r
	}
	byReview := map[string][]contracts.FindingView{}
	for _, f := range findings {
		fv := contracts.FindingView{
			ID: f.ID, Key: f.Key, Severity: f.Severity, PlanSection: f.PlanSection, Title: f.Title,
			Detail: f.Detail, Suggestion: f.Suggestion, Triage: f.Triage, TriageNote: f.TriageNote, TriagedAt: f.TriagedAt,
		}
		if f.SentInRound != nil {
			n := int(*f.SentInRound)
			fv.SentInRound = &n
		}
		byReview[f.ReviewID] = append(byReview[f.ReviewID], fv)
	}
	out := []contracts.ReviewView{}
	for _, r := range runs {
		v := contracts.ReviewView{RunID: r.ID, RunStatus: r.Status, Model: r.Model, CreatedAt: r.CreatedAt, Findings: []contracts.FindingView{}}
		switch _, fromPolicy := byRun[r.ID]; {
		case r.Kind == contracts.KindPlan && fromPolicy:
			v.Source = "policy"
		case r.Kind != contracts.KindReview:
			continue
		}
		if r.PlanVersion != nil {
			v.PlanVersion = int(*r.PlanVersion)
		}
		if rev, ok := byRun[r.ID]; ok {
			v.ID, v.Summary, v.CreatedAt = rev.ID, rev.Summary, rev.CreatedAt
			if f := byReview[rev.ID]; f != nil {
				v.Findings = f
			}
		}
		out = append(out, v)
	}
	return out
}

func (s *Service) runSummary(ctx context.Context, r db.Run) contracts.RunSummary {
	v := contracts.RunSummary{
		ID: r.ID, StoryID: r.StoryID, Kind: r.Kind, ExecutionID: r.ExecutionID, Round: int(r.Round), Status: r.Status, Provider: r.Provider, Model: r.Model,
		Mode: r.Mode, ModeUsed: r.ModeUsed, Fallback: r.Fallback, StoryVersion: int(r.StoryVersion),
		RunnerID: r.RunnerID, Attempt: int(r.Attempt), CostUSD: r.CostUsd, DurationMS: r.DurationMs,
		ModelsUsed: r.ModelsUsed, ErrorKind: r.ErrorKind, Message: r.Message,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, EndedAt: r.EndedAt,
	}
	if r.PlanVersion != nil {
		n := int(*r.PlanVersion)
		v.PlanVersion = &n
	}
	if r.NumTurns != nil {
		n := int(*r.NumTurns)
		v.NumTurns = &n
	}
	if r.Status == contracts.RunQueued || r.Status == contracts.RunRunning {
		if item, err := s.queue.Get(ctx, r.WorkItemID); err == nil {
			v.CancelRequested = item.CancelRequested
		}
	}
	return v
}

// GetRun returns everything stored about a run.
func (s *Service) GetRun(ctx context.Context, id string) (contracts.RunDetail, error) {
	q := s.q()
	r, err := q.GetRun(ctx, id)
	if store.IsNoRows(err) {
		return contracts.RunDetail{}, ErrNotFound
	}
	if err != nil {
		return contracts.RunDetail{}, err
	}
	prompt, err := q.GetSkillBlob(ctx, r.PromptSha256)
	if err != nil {
		return contracts.RunDetail{}, err
	}
	schema, err := q.GetSkillBlob(ctx, r.SchemaSha256)
	if err != nil {
		return contracts.RunDetail{}, err
	}
	detail := contracts.RunDetail{
		RunSummary: s.runSummary(ctx, r),
		SessionID:  r.SessionID,
		BaseCommit: r.BaseCommit,
		BranchHead: r.BranchHead,
		Prompt:     contracts.PromptView{Name: prompt.Name, SHA256: prompt.Sha256, Content: prompt.Content},
		Schema:     contracts.PromptView{Name: schema.Name, SHA256: schema.Sha256, Content: schema.Content},
		Input:      r.Input,
		Output:     r.Output,
		Usage:      r.Usage,
		ModelUsage: r.ModelUsage,
		Subagents:  r.Subagents,
	}
	if r.Kind == contracts.KindImplementation {
		detail.Implementation = s.implementationResult(ctx, q, r)
	}
	return detail, nil
}

// RunEvents returns transcript lines after the cursor.
func (s *Service) RunEvents(ctx context.Context, runID string, after int64, limit int) (contracts.RunEventsPage, error) {
	q := s.q()
	r, err := q.GetRun(ctx, runID)
	if store.IsNoRows(err) {
		return contracts.RunEventsPage{}, ErrNotFound
	}
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := q.ListRunEvents(ctx, db.ListRunEventsParams{RunID: runID, After: after, MaxRows: int32(limit)})
	if err != nil {
		return contracts.RunEventsPage{}, err
	}
	page := contracts.RunEventsPage{Events: make([]contracts.RunEventView, 0, len(rows)), Next: after}
	for _, e := range rows {
		page.Events = append(page.Events, contracts.RunEventView{ID: e.ID, Attempt: int(e.Attempt), Seq: int(e.Seq), Time: e.Ts, Stream: e.Stream, Line: e.Line, WorkItemID: e.WorkItemID, StepAttemptID: attemptID(e.StepAttemptID)})
		page.Next = e.ID
	}
	page.Done = len(rows) < limit && r.Status != contracts.RunQueued && r.Status != contracts.RunRunning
	return page, nil
}

// AppendEvents stores transcript lines published by the runner, with
// credentials masked. Repeated lines (same work item, attempt and seq) are
// ignored. The lines of a task step go to the implementation run of the
// task.
func (s *Service) AppendEvents(ctx context.Context, workItemID string, attempt int, events []contracts.RunEvent) error {
	return s.tx(ctx, func(q *db.Queries) error {
		r, err := q.GetRunByWorkItem(ctx, workItemID)
		if store.IsNoRows(err) {
			if executionID := s.executionOf(workItemID); executionID != "" {
				r, err = s.runForExecutionItem(ctx, q, executionID, workItemID)
			}
		}
		if store.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		stepAttempt, err := s.registerStepAttempt(ctx, q, workItemID, attempt)
		if err != nil {
			return err
		}
		var stepAttemptID *int64
		if stepAttempt != nil {
			stepAttemptID = &stepAttempt.ID
		}
		for _, e := range events {
			stream := e.Stream
			if stream == "" {
				stream = "agent"
			}
			if err := q.InsertRunEvent(ctx, db.InsertRunEventParams{
				RunID: r.ID, WorkItemID: workItemID, Attempt: int32(attempt), Seq: int32(e.Seq), Ts: e.Time, Stream: stream,
				Line:          redactSecrets(strings.ToValidUTF8(strings.ReplaceAll(e.Line, "\x00", ""), "�")),
				StepAttemptID: stepAttemptID,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// RunnerSeen records the capabilities and agents announced by a runner.
func (s *Service) RunnerSeen(ctx context.Context, id string, caps []string, agents []contracts.AgentInfo) {
	if caps == nil {
		caps = []string{}
	}
	if agents == nil {
		agents = []contracts.AgentInfo{}
	}
	raw, err := json.Marshal(agents)
	if err != nil {
		s.log.Warn("runner agents not recorded", "runner_id", id, "error", err)
		raw = []byte("[]")
	}
	if err := s.q().UpsertRunner(ctx, db.UpsertRunnerParams{ID: id, Capabilities: caps, Agents: raw, LastSeenAt: s.now()}); err != nil {
		s.log.Warn("runner not recorded", "runner_id", id, "error", err)
	}
}

// Runners lists the runners seen, with those polling in the last minute
// as online.
func (s *Service) Runners(ctx context.Context) ([]contracts.RunnerView, error) {
	rows, err := s.q().ListRunners(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]contracts.RunnerView, 0, len(rows))
	for _, r := range rows {
		agents := []contracts.AgentInfo{}
		if err := json.Unmarshal(r.Agents, &agents); err != nil || agents == nil {
			agents = []contracts.AgentInfo{}
		}
		out = append(out, contracts.RunnerView{ID: r.ID, Capabilities: r.Capabilities, Agents: agents, LastSeenAt: r.LastSeenAt, Online: now.Sub(r.LastSeenAt) < runnerOnlineWindow})
	}
	return out, nil
}

func lockStory(ctx context.Context, q *db.Queries, id string) (db.Story, error) {
	story, err := q.GetStoryForUpdate(ctx, id)
	if store.IsNoRows(err) {
		return story, ErrNotFound
	}
	return story, err
}

func storyParams(i db.Story) db.UpdateStoryParams {
	return db.UpdateStoryParams{
		ID: i.ID, Title: i.Title, Status: i.Status, StatusReason: i.StatusReason, BaseCommit: i.BaseCommit,
		BranchHead: i.BranchHead, Model: i.Model, ReviewModel: i.ReviewModel, RoundMode: i.RoundMode,
		MaxRounds: i.MaxRounds, CurrentVersion: i.CurrentVersion, SessionID: i.SessionID,
		ApprovedPlanVersion: i.ApprovedPlanVersion, ApprovedAt: i.ApprovedAt, ArchivedAt: i.ArchivedAt,
		LastRunID: i.LastRunID, UpdatedAt: i.UpdatedAt,
	}
}

func newID(prefix string) string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// requiredCapabilities is the union of the enforcement capabilities the
// selections of the units require.
func requiredCapabilities(tasks []contracts.ExecutionTask) []string {
	var out []string
	for _, u := range tasks {
		for _, c := range contracts.RequiredCapabilities(u.Selection) {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
}
