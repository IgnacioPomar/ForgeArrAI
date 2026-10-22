-- name: InsertIdea :exec
INSERT INTO ideas (id, title, status, repo_path, branch, model, review_model, round_mode, max_rounds, space_id, created_at, updated_at)
VALUES (@id, @title, @status, @repo_path, @branch, @model, @review_model, @round_mode, @max_rounds, @space_id, @now, @now);

-- name: GetIdea :one
SELECT * FROM ideas WHERE id = @id;

-- name: GetIdeaForUpdate :one
-- Serializes the changes of an idea. FOR NO KEY UPDATE, as an UPDATE that
-- keeps the id: it does not block the rows that reference the idea (a merge
-- report the circuit inserts while a transaction holding the idea waits for
-- the circuit), which FOR UPDATE would, deadlocking both.
SELECT * FROM ideas WHERE id = @id FOR NO KEY UPDATE;

-- name: ListIdeas :many
-- Archived ideas are left out unless include_archived; an empty statuses
-- keeps every status.
SELECT * FROM ideas
WHERE (@include_archived::boolean OR archived_at IS NULL)
  AND (cardinality(@statuses::text[]) = 0 OR status = ANY(@statuses::text[]))
ORDER BY updated_at DESC;

-- name: ListArchivedIdeas :many
-- Archived ideas of the given notebooks, most recently archived first.
SELECT * FROM ideas
WHERE archived_at IS NOT NULL AND space_id = ANY(@space_ids::uuid[])
ORDER BY archived_at DESC, id
LIMIT @lim OFFSET @off;

-- name: CountArchivedIdeas :one
SELECT count(*) FROM ideas WHERE archived_at IS NOT NULL AND space_id = ANY(@space_ids::uuid[]);

-- name: UpdateIdea :exec
UPDATE ideas SET title = @title, status = @status, status_reason = @status_reason, base_commit = @base_commit,
    branch_head = @branch_head, model = @model, review_model = @review_model, round_mode = @round_mode,
    max_rounds = @max_rounds, current_version = @current_version, session_id = @session_id,
    approved_plan_version = @approved_plan_version, approved_at = @approved_at, archived_at = @archived_at,
    last_run_id = @last_run_id, updated_at = @updated_at
WHERE id = @id;

-- name: SetIdeaArchived :exec
UPDATE ideas SET archived_at = @archived_at WHERE id = @id;

-- name: InsertIdeaVersion :exec
INSERT INTO idea_versions (idea_id, version, body_md, created_at) VALUES (@idea_id, @version, @body_md, @created_at);

-- name: ListIdeaVersions :many
SELECT * FROM idea_versions WHERE idea_id = @idea_id ORDER BY version;

-- name: GetIdeaVersion :one
SELECT * FROM idea_versions WHERE idea_id = @idea_id AND version = @version;

-- name: UpsertPromptBlob :exec
INSERT INTO prompt_blobs (sha256, name, content) VALUES (@sha256, @name, @content)
ON CONFLICT (sha256) DO NOTHING;

-- name: GetPromptBlob :one
SELECT * FROM prompt_blobs WHERE sha256 = @sha256;

-- name: InsertRun :exec
INSERT INTO runs (id, idea_id, kind, round, work_item_id, request_key, status, provider, model, mode,
    idea_version, plan_version, prompt_sha256, schema_sha256, input, execution_id, created_at)
VALUES (@id, @idea_id, @kind, @round, @work_item_id, @request_key, @status, @provider, @model, @mode,
    @idea_version, @plan_version, @prompt_sha256, @schema_sha256, @input, @execution_id, @created_at);

-- name: GetRun :one
SELECT * FROM runs WHERE id = @id;

-- name: GetRunByWorkItemForUpdate :one
SELECT * FROM runs WHERE work_item_id = @work_item_id FOR UPDATE;

-- name: GetRunByWorkItem :one
SELECT * FROM runs WHERE work_item_id = @work_item_id;

-- name: GetRunByRequestKey :one
SELECT * FROM runs WHERE idea_id = @idea_id AND request_key = @request_key;

-- name: ListRunsByIdea :many
SELECT * FROM runs WHERE idea_id = @idea_id ORDER BY created_at, id;

-- name: ListActiveRuns :many
SELECT * FROM runs WHERE status IN ('queued', 'running') ORDER BY created_at;

-- name: CountActiveRunsByIdea :one
SELECT count(*) FROM runs WHERE idea_id = @idea_id AND status IN ('queued', 'running');

-- name: MarkRunLeased :exec
UPDATE runs SET status = 'running', runner_id = @runner_id, attempt = @attempt,
    started_at = COALESCE(started_at, @started_at)
WHERE id = @id AND status IN ('queued', 'running');

-- name: RequeueRun :exec
UPDATE runs SET status = 'queued', error_kind = @error_kind, message = @message
WHERE id = @id AND status IN ('queued', 'running');

-- name: FinishRun :exec
UPDATE runs SET status = @status, session_id = @session_id, mode_used = @mode_used, fallback = @fallback,
    base_commit = @base_commit, branch_head = @branch_head, cost_usd = @cost_usd, duration_ms = @duration_ms,
    num_turns = @num_turns, usage = @usage, model_usage = @model_usage, models_used = @models_used,
    subagents = @subagents, output = @output, error_kind = @error_kind, message = @message,
    plan_version = COALESCE(@plan_version, plan_version), ended_at = @ended_at
WHERE id = @id;

-- name: InsertRunEvent :exec
INSERT INTO run_events (run_id, work_item_id, attempt, seq, ts, stream, line, step_attempt_id)
VALUES (@run_id, @work_item_id, @attempt, @seq, @ts, @stream, @line, @step_attempt_id)
ON CONFLICT (run_id, work_item_id, attempt, seq) DO NOTHING;

-- name: ListLastRunEvents :many
SELECT * FROM run_events WHERE run_id = @run_id ORDER BY id DESC LIMIT @max_rows;

-- name: ListRunEvents :many
SELECT * FROM run_events WHERE run_id = @run_id AND id > @after ORDER BY id LIMIT @max_rows;

-- name: InsertPlanVersion :exec
INSERT INTO plan_versions (idea_id, version, run_id, status, summary, plan_md, assumptions, proposed_title, proposed_branch, proposed_risk, units, split_suggestions, created_at)
VALUES (@idea_id, @version, @run_id, @status, @summary, @plan_md, @assumptions, @proposed_title, @proposed_branch, @proposed_risk, @units, @split_suggestions, @created_at);

-- name: ListPlanVersions :many
SELECT p.*, r.idea_version FROM plan_versions p JOIN runs r ON r.id = p.run_id
WHERE p.idea_id = @idea_id ORDER BY p.version;

-- name: LatestPlanVersion :one
SELECT p.*, r.idea_version FROM plan_versions p JOIN runs r ON r.id = p.run_id
WHERE p.idea_id = @idea_id ORDER BY p.version DESC LIMIT 1;

-- name: GetPlanVersion :one
SELECT p.*, r.idea_version FROM plan_versions p JOIN runs r ON r.id = p.run_id
WHERE p.idea_id = @idea_id AND p.version = @version;

-- name: ForcePlanReady :exec
UPDATE plan_versions SET forced_ready = true WHERE idea_id = @idea_id AND version = @version;

-- name: InsertQuestion :exec
INSERT INTO questions (idea_id, round, key, text, why, options, recommended, allow_free_text, multi_select, blocking, position)
VALUES (@idea_id, @round, @key, @text, @why, @options, @recommended, @allow_free_text, @multi_select, @blocking, @position);

-- name: ListQuestions :many
SELECT * FROM questions WHERE idea_id = @idea_id ORDER BY round, position, key;

-- name: InsertAnswer :exec
INSERT INTO answers (idea_id, round, question_key, selected, free_text, assumed, created_at)
VALUES (@idea_id, @round, @question_key, @selected, @free_text, @assumed, @created_at);

-- name: ListAnswers :many
SELECT * FROM answers WHERE idea_id = @idea_id ORDER BY id;

-- name: MarkAnswersUsed :exec
UPDATE answers SET used_in_round = @used_in_round WHERE idea_id = @idea_id AND used_in_round IS NULL;

-- name: InsertNote :exec
INSERT INTO idea_notes (idea_id, round, position, text, request_key, created_at)
VALUES (@idea_id, @round, @position, @text, @request_key, @created_at)
ON CONFLICT (idea_id, request_key, position) WHERE request_key IS NOT NULL DO NOTHING;

-- name: ListNotes :many
SELECT * FROM idea_notes WHERE idea_id = @idea_id ORDER BY id;

-- name: MarkNotesUsed :exec
UPDATE idea_notes SET used_in_round = @used_in_round WHERE idea_id = @idea_id AND used_in_round IS NULL;

-- name: InsertReview :exec
INSERT INTO reviews (id, idea_id, plan_version, run_id, summary, created_at)
VALUES (@id, @idea_id, @plan_version, @run_id, @summary, @created_at);

-- name: ListReviews :many
SELECT * FROM reviews WHERE idea_id = @idea_id ORDER BY created_at;

-- name: InsertFinding :exec
INSERT INTO findings (id, review_id, idea_id, key, severity, plan_section, title, detail, suggestion, position)
VALUES (@id, @review_id, @idea_id, @key, @severity, @plan_section, @title, @detail, @suggestion, @position);

-- name: ListFindings :many
SELECT * FROM findings WHERE idea_id = @idea_id ORDER BY review_id, position, id;

-- name: GetFindingForUpdate :one
SELECT * FROM findings WHERE id = @id FOR UPDATE;

-- name: TriageFinding :exec
UPDATE findings SET triage = @triage, triage_note = @triage_note, triaged_at = @triaged_at WHERE id = @id;

-- name: MarkFindingsSent :many
UPDATE findings SET sent_in_round = @round
WHERE idea_id = @idea_id AND triage = 'sent_to_planner' AND sent_in_round IS NULL
RETURNING *;

-- name: CountBlockingFindings :one
-- Findings of reviews of a plan version that still block its approval:
-- untriaged, or sent to the planner (the plan must be revised).
SELECT count(*) FROM findings f JOIN reviews v ON v.id = f.review_id
WHERE v.idea_id = @idea_id AND v.plan_version = @plan_version AND f.triage IN ('pending', 'sent_to_planner');

-- Deleting an idea: children first (no ON DELETE CASCADE in the schema).
-- name: ListWorkItemIDsByIdea :many
SELECT work_item_id FROM runs WHERE idea_id = @idea_id;

-- name: DeleteFindingsByIdea :exec
DELETE FROM findings WHERE idea_id = @idea_id;

-- name: DeleteReviewsByIdea :exec
DELETE FROM reviews WHERE idea_id = @idea_id;

-- name: DeleteAnswersByIdea :exec
DELETE FROM answers WHERE idea_id = @idea_id;

-- name: DeleteNotesByIdea :exec
DELETE FROM idea_notes WHERE idea_id = @idea_id;

-- name: DeleteQuestionsByIdea :exec
DELETE FROM questions WHERE idea_id = @idea_id;

-- name: DeletePlanVersionsByIdea :exec
DELETE FROM plan_versions WHERE idea_id = @idea_id;

-- name: DeleteRunEventsByIdea :exec
DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE idea_id = @idea_id);

-- name: DeleteStepAttemptsByIdea :exec
DELETE FROM step_attempts WHERE run_id IN (SELECT id FROM runs WHERE idea_id = @idea_id);

-- name: DeleteReportsByIdea :exec
DELETE FROM implementation_reports WHERE idea_id = @idea_id;

-- name: DeleteRunsByIdea :exec
DELETE FROM runs WHERE idea_id = @idea_id;

-- name: DeleteWorkResults :exec
DELETE FROM work_results WHERE work_item_id = ANY(@ids::text[]);

-- name: DeleteWorkItems :exec
DELETE FROM work_items WHERE id = ANY(@ids::text[]);

-- name: DeleteIdeaVersionsByIdea :exec
DELETE FROM idea_versions WHERE idea_id = @idea_id;

-- name: DeleteIdea :exec
DELETE FROM ideas WHERE id = @id;

-- name: SetIdeaSpace :exec
UPDATE ideas SET space_id = @space_id, updated_at = @updated_at WHERE id = @id;

-- name: ListRunEventsOfItems :many
SELECT * FROM run_events WHERE work_item_id = ANY(@work_item_ids::text[]) AND id > @after ORDER BY id LIMIT @max_rows;

-- name: LockExecutionAttempts :exec
SELECT pg_advisory_xact_lock(hashtextextended('step_attempts:' || @execution_id::text, 0));

-- name: InsertStepAttempt :one
INSERT INTO step_attempts (run_id, execution_id, unit_id, step_id, operation_id, work_item_id, lease_attempt, number, started_at)
VALUES (@run_id, @execution_id, @unit_id, @step_id, @operation_id, @work_item_id, @lease_attempt,
    (SELECT COALESCE(MAX(number), 0) + 1 FROM step_attempts WHERE execution_id = @execution_id AND unit_id = @unit_id AND step_id = @step_id),
    @started_at)
ON CONFLICT (work_item_id, lease_attempt) DO NOTHING
RETURNING *;

-- name: GetStepAttemptByLease :one
SELECT * FROM step_attempts WHERE work_item_id = @work_item_id AND lease_attempt = @lease_attempt;

-- name: GetStepAttempt :one
SELECT * FROM step_attempts WHERE id = @id;

-- name: ListStepAttemptsOfItem :many
SELECT * FROM step_attempts WHERE work_item_id = @work_item_id ORDER BY lease_attempt;

-- name: ListStepAttemptsOfExecution :many
SELECT * FROM step_attempts WHERE execution_id = @execution_id ORDER BY id;

-- name: EndStepAttempts :exec
UPDATE step_attempts SET ended_at = @ended_at WHERE work_item_id = @work_item_id AND ended_at IS NULL;

-- name: ListStepAttemptEvents :many
SELECT * FROM run_events WHERE step_attempt_id = @step_attempt_id AND id > @after ORDER BY id LIMIT @max_rows;

-- name: EndSupersededStepAttempts :exec
UPDATE step_attempts SET ended_at = @ended_at
WHERE work_item_id = @work_item_id AND lease_attempt < @lease_attempt AND ended_at IS NULL;

-- name: EndStepAttemptsOfRun :exec
UPDATE step_attempts SET ended_at = @ended_at WHERE run_id = @run_id AND ended_at IS NULL;

-- name: ListStepAttemptsOfIdea :many
SELECT a.* FROM step_attempts a JOIN runs r ON r.id = a.run_id WHERE r.idea_id = @idea_id ORDER BY a.id;

-- name: ListStepAttemptsWithEvents :many
-- Of the given attempts, those that have at least one transcript line.
SELECT DISTINCT step_attempt_id FROM run_events WHERE step_attempt_id = ANY(@ids::bigint[]);
