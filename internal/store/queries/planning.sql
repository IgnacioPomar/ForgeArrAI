-- name: InsertStory :exec
INSERT INTO stories (id, title, status, repo_path, branch, model, review_model, round_mode, max_rounds, space_id, created_at, updated_at)
VALUES (@id, @title, @status, @repo_path, @branch, @model, @review_model, @round_mode, @max_rounds, @space_id, @now, @now);

-- name: GetStory :one
SELECT * FROM stories WHERE id = @id;

-- name: GetStoryForUpdate :one
-- Serializes the changes of a story. FOR NO KEY UPDATE, as an UPDATE that
-- keeps the id: it does not block the rows that reference the story (a merge
-- report the circuit inserts while a transaction holding the story waits for
-- the circuit), which FOR UPDATE would, deadlocking both.
SELECT * FROM stories WHERE id = @id FOR NO KEY UPDATE;

-- name: ListStories :many
-- Archived stories are left out unless include_archived; an empty statuses
-- keeps every status.
SELECT * FROM stories
WHERE (@include_archived::boolean OR archived_at IS NULL)
  AND (cardinality(@statuses::text[]) = 0 OR status = ANY(@statuses::text[]))
ORDER BY updated_at DESC;

-- name: ListArchivedStories :many
-- Archived stories of the given notebooks, most recently archived first.
SELECT * FROM stories
WHERE archived_at IS NOT NULL AND space_id = ANY(@space_ids::uuid[])
ORDER BY archived_at DESC, id
LIMIT @lim OFFSET @off;

-- name: CountArchivedStories :one
SELECT count(*) FROM stories WHERE archived_at IS NOT NULL AND space_id = ANY(@space_ids::uuid[]);

-- name: UpdateStory :exec
UPDATE stories SET title = @title, status = @status, status_reason = @status_reason, base_commit = @base_commit,
    branch_head = @branch_head, model = @model, review_model = @review_model, round_mode = @round_mode,
    max_rounds = @max_rounds, current_version = @current_version, session_id = @session_id,
    approved_plan_version = @approved_plan_version, approved_at = @approved_at, archived_at = @archived_at,
    last_run_id = @last_run_id, updated_at = @updated_at
WHERE id = @id;

-- name: SetStoryArchived :exec
UPDATE stories SET archived_at = @archived_at WHERE id = @id;

-- name: InsertStoryVersion :exec
INSERT INTO story_versions (story_id, version, body_md, created_at) VALUES (@story_id, @version, @body_md, @created_at);

-- name: ListStoryVersions :many
SELECT * FROM story_versions WHERE story_id = @story_id ORDER BY version;

-- name: GetStoryVersion :one
SELECT * FROM story_versions WHERE story_id = @story_id AND version = @version;

-- name: UpsertSkillBlob :exec
INSERT INTO skill_blobs (sha256, name, content) VALUES (@sha256, @name, @content)
ON CONFLICT (sha256) DO NOTHING;

-- name: GetSkillBlob :one
SELECT * FROM skill_blobs WHERE sha256 = @sha256;

-- name: InsertRun :exec
INSERT INTO runs (id, story_id, kind, round, work_item_id, request_key, status, provider, model, mode,
    story_version, plan_version, prompt_sha256, schema_sha256, input, execution_id, created_at)
VALUES (@id, @story_id, @kind, @round, @work_item_id, @request_key, @status, @provider, @model, @mode,
    @story_version, @plan_version, @prompt_sha256, @schema_sha256, @input, @execution_id, @created_at);

-- name: GetRun :one
SELECT * FROM runs WHERE id = @id;

-- name: GetRunByWorkItemForUpdate :one
SELECT * FROM runs WHERE work_item_id = @work_item_id FOR UPDATE;

-- name: GetRunByWorkItem :one
SELECT * FROM runs WHERE work_item_id = @work_item_id;

-- name: GetRunByRequestKey :one
SELECT * FROM runs WHERE story_id = @story_id AND request_key = @request_key;

-- name: ListRunsByStory :many
SELECT * FROM runs WHERE story_id = @story_id ORDER BY created_at, id;

-- name: ListActiveRuns :many
SELECT * FROM runs WHERE status IN ('queued', 'running') ORDER BY created_at;

-- name: CountActiveRunsByStory :one
SELECT count(*) FROM runs WHERE story_id = @story_id AND status IN ('queued', 'running');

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
INSERT INTO plan_versions (story_id, version, run_id, status, summary, plan_md, assumptions, proposed_title, proposed_branch, proposed_risk, tasks, split_suggestions, created_at)
VALUES (@story_id, @version, @run_id, @status, @summary, @plan_md, @assumptions, @proposed_title, @proposed_branch, @proposed_risk, @tasks, @split_suggestions, @created_at);

-- name: ListPlanVersions :many
SELECT p.*, r.story_version FROM plan_versions p JOIN runs r ON r.id = p.run_id
WHERE p.story_id = @story_id ORDER BY p.version;

-- name: LatestPlanVersion :one
SELECT p.*, r.story_version FROM plan_versions p JOIN runs r ON r.id = p.run_id
WHERE p.story_id = @story_id ORDER BY p.version DESC LIMIT 1;

-- name: GetPlanVersion :one
SELECT p.*, r.story_version FROM plan_versions p JOIN runs r ON r.id = p.run_id
WHERE p.story_id = @story_id AND p.version = @version;

-- name: ForcePlanReady :exec
UPDATE plan_versions SET forced_ready = true WHERE story_id = @story_id AND version = @version;

-- name: InsertQuestion :exec
INSERT INTO questions (story_id, round, key, text, why, options, recommended, allow_free_text, multi_select, blocking, position)
VALUES (@story_id, @round, @key, @text, @why, @options, @recommended, @allow_free_text, @multi_select, @blocking, @position);

-- name: ListQuestions :many
SELECT * FROM questions WHERE story_id = @story_id ORDER BY round, position, key;

-- name: InsertAnswer :exec
INSERT INTO answers (story_id, round, question_key, selected, free_text, assumed, created_at)
VALUES (@story_id, @round, @question_key, @selected, @free_text, @assumed, @created_at);

-- name: ListAnswers :many
SELECT * FROM answers WHERE story_id = @story_id ORDER BY id;

-- name: MarkAnswersUsed :exec
UPDATE answers SET used_in_round = @used_in_round WHERE story_id = @story_id AND used_in_round IS NULL;

-- name: InsertNote :exec
INSERT INTO story_notes (story_id, round, position, text, request_key, created_at, origin)
VALUES (@story_id, @round, @position, @text, @request_key, @created_at, COALESCE(NULLIF(@origin::text, ''), 'user'))
ON CONFLICT (story_id, request_key, position) WHERE request_key IS NOT NULL DO NOTHING;

-- name: ListNotes :many
SELECT * FROM story_notes WHERE story_id = @story_id ORDER BY id;

-- name: MarkNotesUsed :exec
UPDATE story_notes SET used_in_round = @used_in_round WHERE story_id = @story_id AND used_in_round IS NULL;

-- name: InsertReview :exec
INSERT INTO reviews (id, story_id, plan_version, run_id, summary, created_at)
VALUES (@id, @story_id, @plan_version, @run_id, @summary, @created_at);

-- name: ListReviews :many
SELECT * FROM reviews WHERE story_id = @story_id ORDER BY created_at;

-- name: InsertFinding :exec
INSERT INTO findings (id, review_id, story_id, key, severity, plan_section, title, detail, suggestion, position)
VALUES (@id, @review_id, @story_id, @key, @severity, @plan_section, @title, @detail, @suggestion, @position);

-- name: ListFindings :many
SELECT * FROM findings WHERE story_id = @story_id ORDER BY review_id, position, id;

-- name: GetFindingForUpdate :one
SELECT * FROM findings WHERE id = @id FOR UPDATE;

-- name: TriageFinding :exec
UPDATE findings SET triage = @triage, triage_note = @triage_note, triaged_at = @triaged_at WHERE id = @id;

-- name: MarkFindingsSent :many
UPDATE findings SET sent_in_round = @round
WHERE story_id = @story_id AND triage = 'sent_to_planner' AND sent_in_round IS NULL
RETURNING *;

-- name: CountBlockingFindings :one
-- Findings of reviews of a plan version that still block its approval:
-- untriaged, or sent to the planner (the plan must be revised).
SELECT count(*) FROM findings f JOIN reviews v ON v.id = f.review_id
WHERE v.story_id = @story_id AND v.plan_version = @plan_version AND f.triage IN ('pending', 'sent_to_planner');

-- Deleting a story: children first (no ON DELETE CASCADE in the schema).
-- name: ListWorkItemIDsByStory :many
SELECT work_item_id FROM runs WHERE story_id = @story_id;

-- name: DeleteFindingsByStory :exec
DELETE FROM findings WHERE story_id = @story_id;

-- name: DeleteReviewsByStory :exec
DELETE FROM reviews WHERE story_id = @story_id;

-- name: DeleteAnswersByStory :exec
DELETE FROM answers WHERE story_id = @story_id;

-- name: DeleteNotesByStory :exec
DELETE FROM story_notes WHERE story_id = @story_id;

-- name: DeleteQuestionsByStory :exec
DELETE FROM questions WHERE story_id = @story_id;

-- name: DeletePlanVersionsByStory :exec
DELETE FROM plan_versions WHERE story_id = @story_id;

-- name: DeleteRunEventsByStory :exec
DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE story_id = @story_id);

-- name: DeleteStepAttemptsByStory :exec
DELETE FROM step_attempts WHERE run_id IN (SELECT id FROM runs WHERE story_id = @story_id);

-- name: DeleteReportsByStory :exec
DELETE FROM implementation_reports WHERE story_id = @story_id;

-- name: DeleteRunsByStory :exec
DELETE FROM runs WHERE story_id = @story_id;

-- name: DeleteWorkResults :exec
DELETE FROM work_results WHERE work_item_id = ANY(@ids::text[]);

-- name: DeleteWorkItems :exec
DELETE FROM work_items WHERE id = ANY(@ids::text[]);

-- name: DeleteStoryVersionsByStory :exec
DELETE FROM story_versions WHERE story_id = @story_id;

-- name: DeleteStory :exec
DELETE FROM stories WHERE id = @id;

-- name: SetStorySpace :exec
UPDATE stories SET space_id = @space_id, updated_at = @updated_at WHERE id = @id;

-- name: ListRunEventsOfItems :many
SELECT * FROM run_events WHERE work_item_id = ANY(@work_item_ids::text[]) AND id > @after ORDER BY id LIMIT @max_rows;

-- name: LockExecutionAttempts :exec
SELECT pg_advisory_xact_lock(hashtextextended('step_attempts:' || @execution_id::text, 0));

-- name: InsertStepAttempt :one
INSERT INTO step_attempts (run_id, execution_id, task_id, step_id, operation_id, work_item_id, lease_attempt, number, started_at)
VALUES (@run_id, @execution_id, @task_id, @step_id, @operation_id, @work_item_id, @lease_attempt,
    (SELECT COALESCE(MAX(number), 0) + 1 FROM step_attempts WHERE execution_id = @execution_id AND task_id = @task_id AND step_id = @step_id),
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

-- name: ListStepAttemptsOfStory :many
SELECT a.* FROM step_attempts a JOIN runs r ON r.id = a.run_id WHERE r.story_id = @story_id ORDER BY a.id;

-- name: ListStepAttemptsWithEvents :many
-- Of the given attempts, those that have at least one transcript line.
SELECT DISTINCT step_attempt_id FROM run_events WHERE step_attempt_id = ANY(@ids::bigint[]);
