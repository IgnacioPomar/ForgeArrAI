-- name: InsertTaskSelection :exec
INSERT INTO task_selections (story_id, plan_version, task_id, parent_task_id, position, assessment, selection, status, policy_version, proposed_ignored, created_at, updated_at)
VALUES (@story_id, @plan_version, @task_id, sqlc.narg(parent_task_id), @position, @assessment, @selection, @status, @policy_version, @proposed_ignored, @created_at, @created_at);

-- name: ListTaskSelections :many
SELECT * FROM task_selections WHERE story_id = @story_id AND plan_version = @plan_version ORDER BY position, task_id;

-- name: InsertTaskSelectionEvent :exec
INSERT INTO task_selection_events (story_id, plan_version, task_id, kind, author, reason, payload, created_at)
VALUES (@story_id, @plan_version, @task_id, @kind, @author, @reason, @payload, @created_at);

-- name: ListTaskSelectionEvents :many
SELECT * FROM task_selection_events WHERE story_id = @story_id AND plan_version = @plan_version ORDER BY id;

-- name: DeleteTaskSelectionEventsByStory :exec
DELETE FROM task_selection_events WHERE story_id = @story_id;

-- name: DeleteTaskSelectionsByStory :exec
DELETE FROM task_selections WHERE story_id = @story_id;

-- name: SetPlanSelectionPolicyVersion :exec
UPDATE plan_versions SET selection_policy_version = @selection_policy_version
WHERE story_id = @story_id AND version = @version;

-- name: GetPlanSelectionPolicyVersion :one
SELECT selection_policy_version FROM plan_versions WHERE story_id = @story_id AND version = @version;

-- name: GetTaskSelection :one
SELECT * FROM task_selections WHERE story_id = @story_id AND plan_version = @plan_version AND task_id = @task_id;

-- name: UpdateTaskSelection :exec
UPDATE task_selections SET selection = @selection, status = @status, policy_version = @policy_version, updated_at = @updated_at
WHERE story_id = @story_id AND plan_version = @plan_version AND task_id = @task_id;

-- name: UpdatePlanVersionTasks :exec
UPDATE plan_versions SET tasks = @tasks WHERE story_id = @story_id AND version = @version;
