-- name: InsertFlow :exec
INSERT INTO flows (id, space_id, name, global_default, created_at, updated_at)
VALUES (@id, sqlc.narg(space_id), @name, @global_default, @created_at, @created_at);

-- name: GetFlow :one
SELECT * FROM flows WHERE id = @id;

-- name: ListFlowsForSpace :many
SELECT * FROM flows WHERE space_id IS NOT DISTINCT FROM sqlc.narg(space_id)::uuid ORDER BY lower(name);

-- name: GetGlobalDefaultFlow :one
SELECT * FROM flows WHERE global_default;

-- name: SetSpaceDefaultFlow :exec
UPDATE space SET default_flow_id = sqlc.narg(default_flow_id)::uuid, updated_at = @updated_at WHERE id = @id;

-- name: SetStoryFlow :exec
UPDATE stories SET flow_id = sqlc.narg(flow_id)::uuid WHERE id = @id;

-- name: InsertFlowVersion :exec
INSERT INTO flow_versions (flow_id, version, status, definition_json, layout_json, created_at, published_at)
VALUES (@flow_id, @version, @status, @definition_json, sqlc.narg(layout_json), @created_at, sqlc.narg(published_at));

-- name: GetFlowVersion :one
SELECT * FROM flow_versions WHERE flow_id = @flow_id AND version = @version;

-- name: GetDraftFlowVersion :one
SELECT * FROM flow_versions WHERE flow_id = @flow_id AND status = 'draft';

-- name: ListFlowVersions :many
SELECT * FROM flow_versions WHERE flow_id = @flow_id ORDER BY version;

-- Only drafts change; a published version is immutable (see the trigger).
-- name: UpdateFlowDraft :exec
UPDATE flow_versions SET definition_json = @definition_json, layout_json = sqlc.narg(layout_json)
WHERE flow_id = @flow_id AND version = @version AND status = 'draft';

-- name: PublishFlowVersion :exec
UPDATE flow_versions SET status = 'published', published_at = @published_at
WHERE flow_id = @flow_id AND version = @version AND status = 'draft';

-- name: LatestPublishedFlowVersion :one
SELECT * FROM flow_versions WHERE flow_id = @flow_id AND status = 'published' ORDER BY version DESC LIMIT 1;

-- name: RenameFlow :exec
UPDATE flows SET name = @name, updated_at = @updated_at WHERE id = @id;

-- name: ClearGlobalDefaultFlow :exec
UPDATE flows SET global_default = false, updated_at = @updated_at WHERE global_default;

-- name: SetGlobalDefaultFlow :exec
UPDATE flows SET global_default = true, updated_at = @updated_at WHERE id = @id AND space_id IS NULL;

-- name: GetFlowForUpdate :one
SELECT * FROM flows WHERE id = @id FOR UPDATE;

-- name: TouchFlow :exec
UPDATE flows SET updated_at = @updated_at WHERE id = @id;

-- name: ListAllFlows :many
SELECT * FROM flows ORDER BY lower(name);

-- name: LatestFlowVersionNumber :one
SELECT COALESCE(max(version), 0)::int AS version FROM flow_versions WHERE flow_id = @flow_id;

-- name: DeleteFlowDraft :exec
DELETE FROM flow_versions WHERE flow_id = @flow_id AND status = 'draft';
