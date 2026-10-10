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

-- name: SetIdeaRepoPath :exec
UPDATE ideas SET repo_path = @repo_path WHERE id = @id;
