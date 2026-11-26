-- Retirement of the operational history that predates step_attempts (see
-- internal/legacycleanup). Run by hand, with the server stopped.

-- name: ListLegacyExecutions :many
-- Tasks created before the cutoff none of whose steps has an attempt, and
-- those that did not end whether they have attempts or not: starting the
-- server after the migration queues the steps of a running execution again, and
-- its first lease gives it attempts, but it is still an old execution.
SELECT t.id, t.story_id, t.view, t.attempts FROM executions t
WHERE t.created_at < @cutoff::timestamptz
  AND (NOT EXISTS (SELECT 1 FROM step_attempts a WHERE a.execution_id = t.id)
       OR NOT (COALESCE(t.view->>'status', '') IN ('DELIVERED', 'TESTS_GREEN', 'TESTS_FAILED', 'SUPERSEDED')
               OR COALESCE(t.view->>'status', '') LIKE 'BLOCKED%'))
ORDER BY t.created_at, t.id
FOR UPDATE OF t;

-- name: UpdateExecutionDocuments :exec
UPDATE executions SET view = @view, attempts = @attempts, updated_at = @updated_at WHERE id = @id;

-- name: ListRunWorkItemsOfExecutions :many
SELECT work_item_id FROM runs WHERE execution_id = ANY(@execution_ids::text[]);

-- name: FailOpenWorkItems :execrows
-- Items nobody finished: they are not leased or queued any more.
UPDATE work_items SET status = 'FAILED', runner_id = '', lease_expires_at = NULL
WHERE id = ANY(@ids::text[]) AND status IN ('READY', 'LEASED');

-- name: ListActiveOldImplementationRuns :many
-- Runs that are not of the new storage: of a legacy execution, of an execution created
-- before the cutoff, of an execution that does not exist, or of none.
SELECT * FROM runs r
WHERE kind = 'implementation' AND status IN ('queued', 'running')
  AND (execution_id = ANY(@execution_ids::text[]) OR execution_id = ''
       OR NOT EXISTS (SELECT 1 FROM executions t WHERE t.id = r.execution_id)
       OR EXISTS (SELECT 1 FROM executions t WHERE t.id = r.execution_id AND t.created_at < @cutoff::timestamptz))
ORDER BY created_at, id
FOR UPDATE;

-- name: FailLegacyRun :execrows
UPDATE runs SET status = 'failed', error_kind = @error_kind, message = @message, ended_at = @ended_at
WHERE id = @id AND status IN ('queued', 'running');

-- name: InsertLegacyCleanupReport :execrows
INSERT INTO implementation_reports (id, story_id, run_id, outcome, content_md, created_at)
VALUES (@id, @story_id, @run_id, 'failed', @content_md, @created_at)
ON CONFLICT (run_id) WHERE task_id IS NULL DO NOTHING;

-- name: ListStoriesOfExecutionsInStatus :many
SELECT * FROM stories
WHERE status = ANY(@statuses::text[]) AND execution_id = ANY(@execution_ids::text[])
ORDER BY created_at, id
FOR UPDATE;

-- name: SetStoryStatusUnarchived :exec
UPDATE stories SET status = @status, status_reason = @status_reason, archived_at = NULL, updated_at = @updated_at
WHERE id = @id;

-- name: ListIntegrationOperationsInFlightOfExecutions :many
SELECT o.* FROM integration_operations o JOIN story_branches b ON b.id = o.story_branch_id
WHERE o.status IN ('preparing', 'resolving', 'ready', 'publishing') AND b.execution_id = ANY(@execution_ids::text[])
ORDER BY o.created_at, o.id
FOR UPDATE OF o;

-- name: FailIntegrationOperation :execrows
UPDATE integration_operations
SET status = 'failed', reason = @reason, revision = revision + 1, updated_at = @updated_at, completed_at = @updated_at
WHERE id = @id AND status IN ('preparing', 'resolving', 'ready', 'publishing');

-- name: CountLegacyRunEvents :one
-- Lines of the implementation runs that belong to no attempt.
SELECT count(*) FROM run_events e JOIN runs r ON r.id = e.run_id
WHERE r.kind = 'implementation' AND e.step_attempt_id IS NULL;

-- name: DeleteLegacyRunEvents :execrows
DELETE FROM run_events e USING runs r
WHERE r.id = e.run_id AND r.kind = 'implementation' AND e.step_attempt_id IS NULL;

-- name: ListStoryIDs :many
SELECT id FROM stories ORDER BY created_at, id;

-- name: CountActiveOldImplementationRuns :one
SELECT count(*) FROM runs r
WHERE kind = 'implementation' AND status IN ('queued', 'running')
  AND (execution_id = ''
       OR NOT EXISTS (SELECT 1 FROM executions t WHERE t.id = r.execution_id)
       OR EXISTS (SELECT 1 FROM executions t WHERE t.id = r.execution_id AND t.created_at < @cutoff::timestamptz));

-- name: ListStoriesOfLastRunsInStatus :many
SELECT * FROM stories
WHERE status = ANY(@statuses::text[]) AND last_run_id = ANY(@run_ids::text[])
ORDER BY created_at, id
FOR UPDATE;

-- name: CountOpenWorkItems :one
SELECT count(*) FROM work_items WHERE id = ANY(@ids::text[]) AND status IN ('READY', 'LEASED');

-- name: CountRows :one
-- Rows of the tables the cleanup must keep, to compare before and after.
SELECT (SELECT count(*) FROM runs) AS runs, (SELECT count(*) FROM plan_versions) AS plan_versions,
       (SELECT count(*) FROM questions) AS questions, (SELECT count(*) FROM answers) AS answers,
       (SELECT count(*) FROM implementation_reports) AS reports, (SELECT count(*) FROM merge_reports) AS merge_reports,
       (SELECT count(*) FROM task_selections) AS task_selections, (SELECT count(*) FROM stories) AS stories;

-- name: LockLegacyCleanup :exec
-- Two cleanups never run at once.
SELECT pg_advisory_xact_lock(hashtextextended('legacy_cleanup', 0));

-- name: CountWorkItems :one
SELECT count(*) FROM work_items;

-- name: CountStoryReferences :one
-- Stories whose last run or execution no longer exists.
SELECT count(*) FROM stories i
WHERE (i.last_run_id <> '' AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.id = i.last_run_id))
   OR (i.execution_id <> '' AND NOT EXISTS (SELECT 1 FROM executions t WHERE t.id = i.execution_id));

-- name: ListExecutionIDsWithAttempts :many
SELECT DISTINCT execution_id FROM step_attempts WHERE execution_id = ANY(@execution_ids::text[]);

-- name: EndOpenStepAttemptsOfOldWork :execrows
-- The attempts of the runs, executions and work items the cleanup ended: none
-- stays open, as when a run ends in the circuit.
UPDATE step_attempts SET ended_at = @ended_at
WHERE ended_at IS NULL
  AND (run_id = ANY(@run_ids::text[]) OR execution_id = ANY(@execution_ids::text[]) OR work_item_id = ANY(@work_item_ids::text[]));

-- name: CountOpenStepAttemptsOfOldWork :one
-- Open attempts of the given executions and of the runs the cleanup failed.
SELECT count(*) FROM step_attempts a
WHERE a.ended_at IS NULL
  AND (a.execution_id = ANY(@execution_ids::text[])
       OR EXISTS (SELECT 1 FROM runs r WHERE r.id = a.run_id AND r.error_kind = 'legacy_cleanup'));
