package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"dor/internal/planning"
	"dor/internal/uuid"
	"dor/internal/work"
	"dor/pkg/contracts"
)

// PlanningService serves the idea → plan → review phase. Implementations
// return planning.ErrNotFound, planning.ErrInvalid and planning.ErrConflict.
type PlanningService interface {
	ResultListener
	RunnerSeen(ctx context.Context, runnerID string, caps []string, agents []contracts.AgentInfo)
	Leased(ctx context.Context, lease *work.Lease)
	AppendEvents(ctx context.Context, workItemID string, attempt int, events []contracts.RunEvent) error

	Config(ctx context.Context) (contracts.PlanningConfigView, error)
	Runners(ctx context.Context) ([]contracts.RunnerView, error)
	CreateIdea(ctx context.Context, req contracts.CreateIdeaRequest) (contracts.IdeaView, error)
	ListIdeas(ctx context.Context, f contracts.IdeaFilter) ([]contracts.IdeaSummary, error)
	ListArchivedIdeas(ctx context.Context, spaceIDs []string, limit, offset int) (contracts.IdeaPage, error)
	GetIdea(ctx context.Context, id string) (contracts.IdeaView, error)
	UpdateIdea(ctx context.Context, id string, req contracts.UpdateIdeaRequest) (contracts.IdeaView, error)
	CancelIdea(ctx context.Context, id string) (contracts.IdeaView, error)
	DeleteIdea(ctx context.Context, id string) error
	AddVersion(ctx context.Context, id string, req contracts.NewIdeaVersionRequest) (contracts.IdeaView, error)
	StartRound(ctx context.Context, id, requestKey string, req contracts.StartRoundRequest) (contracts.RunSummary, error)
	SubmitAnswers(ctx context.Context, id, requestKey string, req contracts.AnswersRequest) error
	ForceReady(ctx context.Context, id string, version int) error
	Approve(ctx context.Context, id string, version int) error
	Execute(ctx context.Context, id string, req contracts.ExecuteRequest) (contracts.TaskView, error)
	StartReview(ctx context.Context, id, requestKey string, req contracts.StartReviewRequest) (contracts.RunSummary, error)
	TriageFinding(ctx context.Context, findingID string, req contracts.TriageRequest) error
	GetRun(ctx context.Context, id string) (contracts.RunDetail, error)
	RunEvents(ctx context.Context, runID string, after int64, limit int) (contracts.RunEventsPage, error)
	// StepAttemptTranscript reads the transcript of one attempt of a step of a
	// task, by the identity of the attempt.
	StepAttemptTranscript(ctx context.Context, taskID string, attemptID, after int64, limit int) (contracts.RunEventsPage, error)
	// IdeaTrace and TaskTrace are the read-only trace of the calls and
	// commands of an idea or a task; PromptBlob a template or schema by hash.
	IdeaTrace(ctx context.Context, ideaID string, f contracts.TraceFilter) (contracts.IdeaTraceView, error)
	TaskTrace(ctx context.Context, taskID string, f contracts.TraceFilter) (contracts.TaskTraceView, error)
	PromptBlob(ctx context.Context, sha string) (contracts.PromptBlobView, error)
	// IdeaProgress is how far the development of an idea is, by task and step.
	IdeaProgress(ctx context.Context, ideaID string) (contracts.IdeaProgressView, error)
	CancelRun(ctx context.Context, runID string) error
	ArchiveIdea(ctx context.Context, id string, archived bool) (contracts.IdeaView, error)
	ListReports(ctx context.Context, ideaID string) ([]contracts.ImplementationReportView, error)
	GetReport(ctx context.Context, id string) (contracts.ImplementationReportView, error)
	ListRuns(ctx context.Context, kind, ideaID, taskID string, limit int) ([]contracts.RunListItem, error)
	// TaskChanged follows a development task changed outside a result (a
	// person responded to its pause).
	TaskChanged(ctx context.Context, taskID string) error
	// AcceptRedesign applies continue or restart to the redesign requested
	// by a task: a new planner round, and the task waits for its plan.
	AcceptRedesign(ctx context.Context, taskID string, resp contracts.TaskHumanResponse) (contracts.TaskView, error)
	// UpdateTask switches the urgent skip of the publish_unit checks of a
	// task on or off, recording who did it.
	UpdateTask(ctx context.Context, taskID string, req contracts.UpdateTaskRequest) (contracts.TaskView, error)

	PrepareIntegration(ctx context.Context, ideaID, idempotencyKey string) (contracts.IntegrationOperation, error)
	IntegrationOperation(ctx context.Context, ideaID, id string) (contracts.IntegrationOperation, error)
	IntegrationTranscript(ctx context.Context, ideaID, id string, after int64, limit int) (contracts.RunEventsPage, error)
	OverrideIntegration(ctx context.Context, ideaID, id string, req contracts.OverrideIntegrationRequest, publish bool, idempotencyKey string) (contracts.IntegrationOperation, error)
	CreateCorrection(ctx context.Context, ideaID, integrationID string, req contracts.CorrectionRequest) (contracts.TaskSync, error)
	IntegrationComments(ctx context.Context, ideaID, id string) ([]contracts.IntegrationComment, error)
	AddIntegrationComment(ctx context.Context, ideaID, id string, req contracts.AddIntegrationCommentRequest) (contracts.IntegrationComment, error)
	PublishIntegration(ctx context.Context, ideaID, id string, req contracts.PublishIntegrationRequest, idempotencyKey string) (contracts.IntegrationOperation, error)
	CancelIntegration(ctx context.Context, ideaID, id string) (contracts.IntegrationOperation, error)
	RespondIntegration(ctx context.Context, ideaID, id string, resp contracts.IntegrationResponse) (contracts.IntegrationOperation, error)
	MergeReports(ctx context.Context, ideaID string) ([]contracts.MergeReport, error)
	MergeReport(ctx context.Context, id string) (contracts.MergeReport, error)

	// Elaboration conversation of a story (see elaboration.go).
	StartChat(ctx context.Context, ideaID string, req contracts.StartChatRequest) (contracts.IdeaChatView, error)
	GetChat(ctx context.Context, ideaID string) (contracts.IdeaChatView, error)
	PostMessage(ctx context.Context, ideaID, requestKey string, req contracts.PostChatMessageRequest) (contracts.IdeaChatView, error)
	RetryMessage(ctx context.Context, ideaID, messageID, requestKey string, req contracts.RetryChatMessageRequest) (contracts.IdeaChatView, error)
	CancelMessage(ctx context.Context, ideaID, messageID string) (contracts.IdeaChatView, error)
	SaveDraft(ctx context.Context, ideaID string, req contracts.SaveDraftRequest) (contracts.IdeaChatView, error)
	ApplyDraft(ctx context.Context, ideaID, draftID string, req contracts.ApplyDraftRequest) (contracts.IdeaView, error)
	SetChatPrompt(ctx context.Context, ideaID string, req contracts.SetChatPromptRequest) (contracts.IdeaChatView, error)
}

const CodeConflict = "conflict"

func (a *api) planningRoutes(mux *http.ServeMux) {
	a.elaborationRoutes(mux)
	a.registerTrace(mux)
	mux.HandleFunc("GET /api/v1/config", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		cfg, err := a.deps.Planning.Config(r.Context())
		if err == nil {
			writeJSON(w, http.StatusOK, cfg)
		}
		return err
	}))
	// The server issues the Idempotency-Key so the web UI does not depend on
	// crypto.randomUUID, which browsers hide on plain-HTTP origins.
	mux.HandleFunc("GET /api/v1/idempotency-key", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		writeJSON(w, http.StatusOK, map[string]string{"key": uuid.NewV7()})
		return nil
	}))
	// ?unassigned=true lists the registry instead (see registryRoutes).
	planningRunners := a.planning(func(w http.ResponseWriter, r *http.Request) error {
		runners, err := a.deps.Planning.Runners(r.Context())
		if err == nil {
			writeJSON(w, http.StatusOK, runners)
		}
		return err
	})
	mux.HandleFunc("GET /api/v1/runners", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("unassigned") {
			a.unassignedRunners(w, r)
			return
		}
		planningRunners(w, r)
	})
	mux.HandleFunc("POST /api/v1/ideas", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CreateIdeaRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		view, err := a.deps.Planning.CreateIdea(r.Context(), req)
		if err == nil {
			writeJSON(w, http.StatusCreated, view)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/ideas", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		// Archived ideas are left out unless include_archived=true; status
		// keeps the given statuses (comma separated).
		filter := contracts.IdeaFilter{IncludeArchived: r.URL.Query().Get("include_archived") == "true"}
		if st := r.URL.Query().Get("status"); st != "" {
			filter.Statuses = strings.Split(st, ",")
		}
		ideas, err := a.deps.Planning.ListIdeas(r.Context(), filter)
		if err == nil && r.URL.Query().Get("include_cancelled") != "true" && !slices.Contains(filter.Statuses, contracts.IdeaCancelled) {
			ideas = slices.DeleteFunc(ideas, func(i contracts.IdeaSummary) bool { return i.Status == contracts.IdeaCancelled })
		}
		// space_id keeps the ideas of one notebook; include_descendants adds
		// those of every notebook below it.
		if spaceID := r.URL.Query().Get("space_id"); err == nil && spaceID != "" {
			ids := []string{spaceID}
			if r.URL.Query().Get("include_descendants") == "true" && a.deps.Spaces != nil {
				if ids, err = a.deps.Spaces.DescendantIDs(r.Context(), spaceID); err != nil {
					a.spaceError(w, err)
					return nil
				}
			}
			ideas = slices.DeleteFunc(ideas, func(i contracts.IdeaSummary) bool { return !slices.Contains(ids, i.SpaceID) })
		}
		if err == nil {
			writeJSON(w, http.StatusOK, ideas)
		}
		return err
	}))
	// One page of the archived ideas of a notebook (and, with
	// include_descendants, of the notebooks below it), most recently archived
	// first. Cancelled ideas are included.
	mux.HandleFunc("GET /api/v1/ideas/archived", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		query := r.URL.Query()
		spaceID := query.Get("space_id")
		if spaceID == "" {
			return badRequest(errors.New("space_id is required"))
		}
		limit, offset := 20, 0
		if v := query.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return badRequest(errors.New("limit must be an integer"))
			}
			limit = min(max(n, 1), 100)
		}
		if v := query.Get("offset"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return badRequest(errors.New("offset must be a non-negative integer"))
			}
			offset = n
		}
		ids := []string{spaceID}
		if a.deps.Spaces != nil {
			var err error
			if query.Get("include_descendants") == "true" {
				ids, err = a.deps.Spaces.DescendantIDs(r.Context(), spaceID)
			} else {
				_, err = a.deps.Spaces.Get(r.Context(), spaceID)
			}
			if err != nil {
				a.spaceError(w, err)
				return nil
			}
		}
		page, err := a.deps.Planning.ListArchivedIdeas(r.Context(), ids, limit, offset)
		if err == nil {
			writeJSON(w, http.StatusOK, page)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/ideas/{id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		view, err := a.deps.Planning.GetIdea(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("PATCH /api/v1/ideas/{id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.UpdateIdeaRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		view, err := a.deps.Planning.UpdateIdea(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/cancel", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		view, err := a.deps.Planning.CancelIdea(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("DELETE /api/v1/ideas/{id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Planning.DeleteIdea(r.Context(), r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/versions", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.NewIdeaVersionRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		view, err := a.deps.Planning.AddVersion(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusCreated, view)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/rounds", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.StartRoundRequest
		if err := decodeOptional(r, &req); err != nil {
			return badRequest(err)
		}
		run, err := a.deps.Planning.StartRound(r.Context(), r.PathValue("id"), r.Header.Get("Idempotency-Key"), req)
		if err == nil {
			writeJSON(w, http.StatusAccepted, run)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/answers", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.AnswersRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		id := r.PathValue("id")
		if err := a.deps.Planning.SubmitAnswers(r.Context(), id, r.Header.Get("Idempotency-Key"), req); err != nil {
			return err
		}
		if req.StartNextRound {
			key := r.Header.Get("Idempotency-Key")
			if _, err := a.deps.Planning.StartRound(r.Context(), id, key, contracts.StartRoundRequest{}); err != nil {
				return err
			}
		}
		return a.writeIdea(w, r, id)
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/force-ready", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.PlanVersionRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		if err := a.deps.Planning.ForceReady(r.Context(), r.PathValue("id"), req.PlanVersion); err != nil {
			return err
		}
		return a.writeIdea(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/approve", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.PlanVersionRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		if err := a.deps.Planning.Approve(r.Context(), r.PathValue("id"), req.PlanVersion); err != nil {
			return err
		}
		return a.writeIdea(w, r, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/execute", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.ExecuteRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		task, err := a.deps.Planning.Execute(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusAccepted, task)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/reviews", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.StartReviewRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		run, err := a.deps.Planning.StartReview(r.Context(), r.PathValue("id"), r.Header.Get("Idempotency-Key"), req)
		if err == nil {
			writeJSON(w, http.StatusAccepted, run)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/findings/{id}/triage", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.TriageRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		if err := a.deps.Planning.TriageFinding(r.Context(), r.PathValue("id"), req); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("GET /api/v1/runs/{id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		run, err := a.deps.Planning.GetRun(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, run)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/runs/{id}/events", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page, err := a.deps.Planning.RunEvents(r.Context(), r.PathValue("id"), after, limit)
		if err == nil {
			writeJSON(w, http.StatusOK, page)
		}
		return err
	}))
	// The transcript paged by cursor (the id of the last event received).
	mux.HandleFunc("GET /api/v1/runs/{id}/transcript", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		cursor, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page, err := a.deps.Planning.RunEvents(r.Context(), r.PathValue("id"), cursor, limit)
		if err == nil {
			writeJSON(w, http.StatusOK, page)
		}
		return err
	}))
	// The transcript of one attempt of a step of a task, paged by cursor.
	mux.HandleFunc("GET /api/v1/tasks/{id}/attempts/{attempt_id}/transcript", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		attemptID, err := strconv.ParseInt(r.PathValue("attempt_id"), 10, 64)
		if err != nil || attemptID <= 0 {
			return planning.ErrNotFound
		}
		cursor, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page, err := a.deps.Planning.StepAttemptTranscript(r.Context(), r.PathValue("id"), attemptID, cursor, limit)
		if err == nil {
			writeJSON(w, http.StatusOK, page)
		}
		return err
	}))
	// How far the development of the idea is: tasks, steps, attempts.
	mux.HandleFunc("GET /api/v1/ideas/{id}/progress", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		progress, err := a.deps.Planning.IdeaProgress(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, progress)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/runs", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		runs, err := a.deps.Planning.ListRuns(r.Context(), r.URL.Query().Get("type"), r.URL.Query().Get("idea_id"), r.URL.Query().Get("task_id"), limit)
		if err == nil {
			writeJSON(w, http.StatusOK, runs)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/archive", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		view, err := a.deps.Planning.ArchiveIdea(r.Context(), r.PathValue("id"), true)
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/unarchive", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		view, err := a.deps.Planning.ArchiveIdea(r.Context(), r.PathValue("id"), false)
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/ideas/{id}/reports", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		reports, err := a.deps.Planning.ListReports(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, reports)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/integration/prepare", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		op, err := a.deps.Planning.PrepareIntegration(r.Context(), r.PathValue("id"), r.Header.Get("Idempotency-Key"))
		if err == nil {
			writeJSON(w, http.StatusAccepted, op)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/ideas/{id}/integrations/{integration_id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		op, err := a.deps.Planning.IntegrationOperation(r.Context(), r.PathValue("id"), r.PathValue("integration_id"))
		if err == nil {
			writeJSON(w, http.StatusOK, op)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/ideas/{id}/integrations/{integration_id}/transcript", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		cursor, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page, err := a.deps.Planning.IntegrationTranscript(r.Context(), r.PathValue("id"), r.PathValue("integration_id"), cursor, limit)
		if err == nil {
			writeJSON(w, http.StatusOK, page)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/ideas/{id}/integrations/{integration_id}/comments", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		comments, err := a.deps.Planning.IntegrationComments(r.Context(), r.PathValue("id"), r.PathValue("integration_id"))
		if err == nil {
			writeJSON(w, http.StatusOK, comments)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/integrations/{integration_id}/comments", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.AddIntegrationCommentRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		comment, err := a.deps.Planning.AddIntegrationComment(r.Context(), r.PathValue("id"), r.PathValue("integration_id"), req)
		if err == nil {
			writeJSON(w, http.StatusCreated, comment)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/integrations/{integration_id}/publish", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.PublishIntegrationRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		op, err := a.deps.Planning.PublishIntegration(r.Context(), r.PathValue("id"), r.PathValue("integration_id"), req, r.Header.Get("Idempotency-Key"))
		if err == nil {
			writeJSON(w, http.StatusAccepted, op)
		}
		return err
	}))
	// Integrates the candidate of a failed operation although its checks failed; ?publish=false only accepts it.
	mux.HandleFunc("POST /api/v1/ideas/{id}/integrations/{integration_id}/override", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.OverrideIntegrationRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		op, err := a.deps.Planning.OverrideIntegration(r.Context(), r.PathValue("id"), r.PathValue("integration_id"), req, r.URL.Query().Get("publish") != "false", r.Header.Get("Idempotency-Key"))
		if err == nil {
			writeJSON(w, http.StatusAccepted, op)
		}
		return err
	}))
	// Appends a correction unit to the idea after bringing the target into its branch.
	mux.HandleFunc("POST /api/v1/ideas/{id}/integrations/{integration_id}/correction", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.CorrectionRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		sync, err := a.deps.Planning.CreateCorrection(r.Context(), r.PathValue("id"), r.PathValue("integration_id"), req)
		if err == nil {
			writeJSON(w, http.StatusAccepted, sync)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/integrations/{integration_id}/cancel", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		op, err := a.deps.Planning.CancelIntegration(r.Context(), r.PathValue("id"), r.PathValue("integration_id"))
		if err == nil {
			writeJSON(w, http.StatusOK, op)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/ideas/{id}/integrations/{integration_id}/respond", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var resp contracts.IntegrationResponse
		if err := decode(r, &resp); err != nil {
			return badRequest(err)
		}
		op, err := a.deps.Planning.RespondIntegration(r.Context(), r.PathValue("id"), r.PathValue("integration_id"), resp)
		if err == nil {
			writeJSON(w, http.StatusOK, op)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/ideas/{id}/merge-reports", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		reports, err := a.deps.Planning.MergeReports(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, reports)
		}
		return err
	}))
	// ?format=md downloads the deterministic Markdown of the report.
	mux.HandleFunc("GET /api/v1/merge-reports/{id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		report, err := a.deps.Planning.MergeReport(r.Context(), r.PathValue("id"))
		if err != nil {
			return err
		}
		if r.URL.Query().Get("format") == "md" {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="merge-report-`+report.ID+`.md"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(report.ContentMD))
			return nil
		}
		writeJSON(w, http.StatusOK, report)
		return nil
	}))
	mux.HandleFunc("PATCH /api/v1/tasks/{id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		var req contracts.UpdateTaskRequest
		if err := decode(r, &req); err != nil {
			return badRequest(err)
		}
		view, err := a.deps.Planning.UpdateTask(r.Context(), r.PathValue("id"), req)
		if err == nil {
			writeJSON(w, http.StatusOK, view)
		}
		return err
	}))
	mux.HandleFunc("GET /api/v1/reports/{id}", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		report, err := a.deps.Planning.GetReport(r.Context(), r.PathValue("id"))
		if err == nil {
			writeJSON(w, http.StatusOK, report)
		}
		return err
	}))
	mux.HandleFunc("POST /api/v1/runs/{id}/cancel", a.planning(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.deps.Planning.CancelRun(r.Context(), r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusAccepted)
		return nil
	}))
}

type badRequestError struct{ err error }

func (e badRequestError) Error() string { return e.err.Error() }

func badRequest(err error) error { return badRequestError{err} }

// planning adapts a handler that returns an error to the API error format.
func (a *api) planning(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.deps.Planning == nil {
			a.fail(w, http.StatusNotImplemented, "not_implemented")
			return
		}
		if err := h(w, r); err != nil {
			a.planningError(w, err)
		}
	}
}

func (a *api) planningError(w http.ResponseWriter, err error) {
	var bad badRequestError
	switch {
	case errors.As(err, &bad):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, bad.Error(), requestID(a.deps))
	case errors.Is(err, planning.ErrNotFound):
		a.fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, planning.ErrFlowNotRunnable):
		writeErrorMessage(w, http.StatusUnprocessableEntity, CodeInvalidRequest, err.Error(), requestID(a.deps))
	case errors.Is(err, planning.ErrInvalid):
		writeErrorMessage(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), requestID(a.deps))
	case errors.Is(err, planning.ErrConflict):
		writeErrorMessage(w, http.StatusConflict, CodeConflict, err.Error(), requestID(a.deps))
	default:
		a.log.Error("planning operation failed", "error", err)
		a.fail(w, http.StatusInternalServerError, CodeInternal)
	}
}

func (a *api) writeIdea(w http.ResponseWriter, r *http.Request, id string) error {
	view, err := a.deps.Planning.GetIdea(r.Context(), id)
	if err == nil {
		writeJSON(w, http.StatusOK, view)
	}
	return err
}

// decodeOptional accepts an empty body as the zero value.
func decodeOptional(r *http.Request, v any) error {
	if r.ContentLength == 0 {
		return nil
	}
	return decode(r, v)
}

// authenticate requires the configured bearer tokens: the runner token on
// /runner/v1 and the API token on /api/v1, except GET /api/v1/config that
// tells the UI whether to ask for one. The read-only API token is accepted
// on /api/v1 only for GET and HEAD; any other method answers 403.
func (a *api) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/runner/"):
			if a.deps.RunnerToken != "" && !bearerIs(r, a.deps.RunnerToken) {
				a.fail(w, http.StatusUnauthorized, CodeUnauthorized)
				return
			}
		case strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/v1/config":
			if a.deps.APIToken == "" && a.deps.ReadOnlyAPIToken == "" {
				break
			}
			switch {
			case bearerIs(r, a.deps.APIToken):
			case bearerIs(r, a.deps.ReadOnlyAPIToken):
				if !strings.HasPrefix(r.URL.Path, "/api/v1/") || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
					a.fail(w, http.StatusForbidden, CodeForbidden)
					return
				}
				a.log.Info("read-only api request", "principal", PrincipalReadOnlyToken, "method", r.Method, "path", r.URL.Path)
			default:
				a.fail(w, http.StatusUnauthorized, CodeUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// bearerIs reports whether the request carries the bearer token want. An
// empty want matches nothing, so an unset token never admits a caller.
func bearerIs(r *http.Request, want string) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// PrincipalReadOnlyToken is the principal recorded in the log of every request
// authenticated with the read-only API token.
const PrincipalReadOnlyToken = "api-token-ro"

const CodeUnauthorized = "unauthorized"
