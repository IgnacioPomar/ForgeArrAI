-- name: UpsertTask :exec
INSERT INTO tasks (id, idea_id, req, view, executions, created_at, updated_at)
VALUES (@id, @idea_id, @req, @view, @executions, @created_at, @updated_at)
ON CONFLICT (id) DO UPDATE SET req = EXCLUDED.req, view = EXCLUDED.view,
    executions = EXCLUDED.executions, updated_at = EXCLUDED.updated_at;

-- name: ListTasks :many
SELECT * FROM tasks ORDER BY created_at, id;

-- name: SetIdeaExecution :exec
UPDATE ideas SET execution_task_id = @execution_task_id, execution_model = @execution_model, updated_at = @updated_at
WHERE id = @id;

-- name: InsertUnitBudgetEvent :exec
INSERT INTO unit_budget_events (task_id, seq, idea_id, unit_id, kind, dimension, threshold, spent_usd, limit_usd, elapsed_ms, limit_minutes, author, payload, created_at)
VALUES (@task_id, @seq, @idea_id, @unit_id, @kind, @dimension, @threshold, @spent_usd, @limit_usd, @elapsed_ms, @limit_minutes, @author, @payload, @created_at)
ON CONFLICT (task_id, seq) DO NOTHING;

-- name: ListUnitBudgetEvents :many
SELECT * FROM unit_budget_events WHERE task_id = @task_id ORDER BY seq;

-- name: ListTaskUnitViews :many
-- Only the units of the view (the calibration needs no more), optionally of
-- one idea and of the tasks created since a date.
SELECT id, idea_id, jsonb_build_object('id', id, 'units', COALESCE(view->'units', '[]'::jsonb))::jsonb AS view
FROM tasks
WHERE (@idea_id::text = '' OR idea_id = @idea_id::text)
  AND created_at >= @since::timestamptz
ORDER BY created_at, id;
