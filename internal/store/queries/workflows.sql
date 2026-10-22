-- name: InsertWorkflow :exec
INSERT INTO workflows (id, space_id, name, global_default, created_at, updated_at)
VALUES (@id, sqlc.narg(space_id), @name, @global_default, @created_at, @created_at);

-- name: GetWorkflow :one
SELECT * FROM workflows WHERE id = @id;

-- name: ListWorkflowsForSpace :many
SELECT * FROM workflows WHERE space_id IS NOT DISTINCT FROM sqlc.narg(space_id)::uuid ORDER BY lower(name);

-- name: GetGlobalDefaultWorkflow :one
SELECT * FROM workflows WHERE global_default;

-- name: SetSpaceDefaultWorkflow :exec
UPDATE space SET default_workflow_id = sqlc.narg(default_workflow_id)::uuid, updated_at = @updated_at WHERE id = @id;

-- name: SetStoryWorkflow :exec
UPDATE stories SET workflow_id = sqlc.narg(workflow_id)::uuid WHERE id = @id;

-- name: InsertWorkflowVersion :exec
INSERT INTO workflow_versions (workflow_id, version, status, definition_json, layout_json, created_at, published_at)
VALUES (@workflow_id, @version, @status, @definition_json, sqlc.narg(layout_json), @created_at, sqlc.narg(published_at));

-- name: GetWorkflowVersion :one
SELECT * FROM workflow_versions WHERE workflow_id = @workflow_id AND version = @version;

-- name: GetDraftWorkflowVersion :one
SELECT * FROM workflow_versions WHERE workflow_id = @workflow_id AND status = 'draft';

-- name: ListWorkflowVersions :many
SELECT * FROM workflow_versions WHERE workflow_id = @workflow_id ORDER BY version;

-- Only drafts change; a published version is immutable (see the trigger).
-- name: UpdateWorkflowDraft :exec
UPDATE workflow_versions SET definition_json = @definition_json, layout_json = sqlc.narg(layout_json)
WHERE workflow_id = @workflow_id AND version = @version AND status = 'draft';

-- name: PublishWorkflowVersion :exec
UPDATE workflow_versions SET status = 'published', published_at = @published_at
WHERE workflow_id = @workflow_id AND version = @version AND status = 'draft';

-- name: LatestPublishedWorkflowVersion :one
SELECT * FROM workflow_versions WHERE workflow_id = @workflow_id AND status = 'published' ORDER BY version DESC LIMIT 1;

-- name: RenameWorkflow :exec
UPDATE workflows SET name = @name, updated_at = @updated_at WHERE id = @id;

-- name: ClearGlobalDefaultWorkflow :exec
UPDATE workflows SET global_default = false, updated_at = @updated_at WHERE global_default;

-- name: SetGlobalDefaultWorkflow :exec
UPDATE workflows SET global_default = true, updated_at = @updated_at WHERE id = @id AND space_id IS NULL;

-- name: GetWorkflowForUpdate :one
SELECT * FROM workflows WHERE id = @id FOR UPDATE;

-- name: TouchWorkflow :exec
UPDATE workflows SET updated_at = @updated_at WHERE id = @id;

-- name: ListAllWorkflows :many
SELECT * FROM workflows ORDER BY lower(name);

-- name: LatestWorkflowVersionNumber :one
SELECT COALESCE(max(version), 0)::int AS version FROM workflow_versions WHERE workflow_id = @workflow_id;

-- name: DeleteWorkflowDraft :exec
DELETE FROM workflow_versions WHERE workflow_id = @workflow_id AND status = 'draft';
