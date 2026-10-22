-- name: UpsertExecution :exec
INSERT INTO executions (id, story_id, req, view, attempts, created_at, updated_at)
VALUES (@id, @story_id, @req, @view, @attempts, @created_at, @updated_at)
ON CONFLICT (id) DO UPDATE SET req = EXCLUDED.req, view = EXCLUDED.view,
    attempts = EXCLUDED.attempts, updated_at = EXCLUDED.updated_at;

-- name: ListExecutions :many
SELECT * FROM executions ORDER BY created_at, id;

-- name: SetStoryExecution :exec
UPDATE stories SET execution_id = @execution_id, execution_model = @execution_model, updated_at = @updated_at
WHERE id = @id;

-- name: InsertUnitBudgetEvent :exec
INSERT INTO unit_budget_events (execution_id, seq, story_id, unit_id, kind, dimension, threshold, spent_usd, limit_usd, elapsed_ms, limit_minutes, author, payload, created_at)
VALUES (@execution_id, @seq, @story_id, @unit_id, @kind, @dimension, @threshold, @spent_usd, @limit_usd, @elapsed_ms, @limit_minutes, @author, @payload, @created_at)
ON CONFLICT (execution_id, seq) DO NOTHING;

-- name: ListUnitBudgetEvents :many
SELECT * FROM unit_budget_events WHERE execution_id = @execution_id ORDER BY seq;

-- name: ListExecutionUnitViews :many
-- Only the units of the view (the calibration needs no more), optionally of
-- one story and of the executions created since a date.
SELECT id, story_id, jsonb_build_object('id', id, 'units', COALESCE(view->'units', '[]'::jsonb))::jsonb AS view
FROM executions
WHERE (@story_id::text = '' OR story_id = @story_id::text)
  AND created_at >= @since::timestamptz
ORDER BY created_at, id;
