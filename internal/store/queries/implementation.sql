-- name: ListRuns :many
-- Runs of every idea, newest first. Empty kind, idea_id or execution_id match any.
SELECT sqlc.embed(r), i.title AS idea_title FROM runs r JOIN ideas i ON i.id = r.idea_id
WHERE (@kind::text = '' OR r.kind = @kind::text) AND (@idea_id::text = '' OR r.idea_id = @idea_id::text)
  AND (@execution_id::text = '' OR r.execution_id = @execution_id::text)
ORDER BY r.created_at DESC, r.id DESC
LIMIT @max_rows;

-- name: GetRunByExecutionForUpdate :one
SELECT * FROM runs WHERE execution_id = @execution_id ORDER BY created_at DESC LIMIT 1 FOR UPDATE;

-- name: GetRunByExecution :one
SELECT * FROM runs WHERE execution_id = @execution_id ORDER BY created_at DESC LIMIT 1;

-- name: CountImplementationRuns :one
SELECT count(*) FROM runs WHERE idea_id = @idea_id AND kind = 'implementation';

-- name: MarkExecutionRunLeased :exec
UPDATE runs SET status = 'running', runner_id = @runner_id, attempt = @attempt,
    started_at = COALESCE(started_at, @started_at)
WHERE execution_id = @execution_id AND status IN ('queued', 'running');

-- name: InsertImplementationReport :exec
INSERT INTO implementation_reports (id, idea_id, run_id, outcome, content_md, created_at)
VALUES (@id, @idea_id, @run_id, @outcome, @content_md, @created_at);

-- name: ListImplementationReports :many
-- Newest first.
SELECT * FROM implementation_reports WHERE idea_id = @idea_id ORDER BY created_at DESC, id DESC;

-- name: GetImplementationReport :one
SELECT * FROM implementation_reports WHERE id = @id;

-- name: GetImplementationReportByRun :one
SELECT * FROM implementation_reports WHERE run_id = @run_id;
