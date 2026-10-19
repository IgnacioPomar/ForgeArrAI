-- name: InsertPromptTemplate :exec
INSERT INTO prompt_templates (key, name, role, created_at) VALUES (@key, @name, @role, @created_at);

-- name: GetPromptTemplate :one
SELECT * FROM prompt_templates WHERE key = @key;

-- name: ListPromptTemplates :many
SELECT * FROM prompt_templates ORDER BY key;

-- name: InsertPromptVersion :exec
INSERT INTO prompt_versions (key, version, status, sha256, schema_sha256, created_at, published_at)
VALUES (@key, @version, @status, @sha256, sqlc.narg(schema_sha256), @created_at, sqlc.narg(published_at));

-- name: GetPromptVersion :one
SELECT * FROM prompt_versions WHERE key = @key AND version = @version;

-- name: GetDraftPromptVersion :one
SELECT * FROM prompt_versions WHERE key = @key AND status = 'draft';

-- name: ListPromptVersions :many
SELECT * FROM prompt_versions WHERE key = @key ORDER BY version;

-- Only drafts change; a published version is immutable (see the trigger).
-- name: UpdatePromptDraft :exec
UPDATE prompt_versions SET sha256 = @sha256, schema_sha256 = sqlc.narg(schema_sha256)
WHERE key = @key AND version = @version AND status = 'draft';

-- name: PublishPromptVersion :exec
UPDATE prompt_versions SET status = 'published', published_at = @published_at
WHERE key = @key AND version = @version AND status = 'draft';

-- name: GetPromptTemplateForUpdate :one
SELECT * FROM prompt_templates WHERE key = @key FOR UPDATE;

-- name: LatestPromptVersionNumber :one
SELECT COALESCE(max(version), 0)::int AS version FROM prompt_versions WHERE key = @key;

-- name: LatestPublishedPromptVersion :one
SELECT * FROM prompt_versions WHERE key = @key AND status = 'published' ORDER BY version DESC LIMIT 1;
