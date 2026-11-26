-- name: ListRuns :many
-- Runs of every story, newest first. Empty kind, story_id or execution_id match any.
SELECT sqlc.embed(r), i.title AS story_title FROM runs r JOIN stories i ON i.id = r.story_id
WHERE (@kind::text = '' OR r.kind = @kind::text) AND (@story_id::text = '' OR r.story_id = @story_id::text)
  AND (@execution_id::text = '' OR r.execution_id = @execution_id::text)
ORDER BY r.created_at DESC, r.id DESC
LIMIT @max_rows;

-- name: GetRunByExecutionForUpdate :one
SELECT * FROM runs WHERE execution_id = @execution_id ORDER BY created_at DESC LIMIT 1 FOR UPDATE;

-- name: GetRunByExecution :one
SELECT * FROM runs WHERE execution_id = @execution_id ORDER BY created_at DESC LIMIT 1;

-- name: CountImplementationRuns :one
SELECT count(*) FROM runs WHERE story_id = @story_id AND kind = 'implementation';

-- name: MarkExecutionRunLeased :exec
UPDATE runs SET status = 'running', runner_id = @runner_id, attempt = @attempt,
    started_at = COALESCE(started_at, @started_at)
WHERE execution_id = @execution_id AND status IN ('queued', 'running');

-- name: InsertImplementationReport :exec
INSERT INTO implementation_reports (id, story_id, run_id, outcome, content_md, created_at)
VALUES (@id, @story_id, @run_id, @outcome, @content_md, @created_at);

-- name: ListImplementationReports :many
-- Newest first.
SELECT * FROM implementation_reports WHERE story_id = @story_id ORDER BY created_at DESC, id DESC;

-- name: GetImplementationReport :one
SELECT * FROM implementation_reports WHERE id = @id;

-- name: GetImplementationReportByRun :one
SELECT * FROM implementation_reports WHERE run_id = @run_id AND task_id IS NULL;

-- name: InsertTaskReport :exec
-- The report of a Task split into Subtasks, written by the Task reporter.
INSERT INTO implementation_reports (id, story_id, run_id, task_id, outcome, content_md, created_at)
VALUES (@id, @story_id, @run_id, @task_id, @outcome, @content_md, @created_at)
ON CONFLICT (run_id, task_id) WHERE task_id IS NOT NULL DO NOTHING;
