-- name: InsertSkill :exec
INSERT INTO skills (key, name, role, created_at) VALUES (@key, @name, @role, @created_at);

-- name: GetSkill :one
SELECT * FROM skills WHERE key = @key;

-- name: ListSkills :many
SELECT * FROM skills ORDER BY key;

-- name: InsertSkillVersion :exec
INSERT INTO skill_versions (key, version, status, sha256, schema_sha256, created_at, published_at)
VALUES (@key, @version, @status, @sha256, sqlc.narg(schema_sha256), @created_at, sqlc.narg(published_at));

-- name: GetSkillVersion :one
SELECT * FROM skill_versions WHERE key = @key AND version = @version;

-- name: GetDraftSkillVersion :one
SELECT * FROM skill_versions WHERE key = @key AND status = 'draft';

-- name: ListSkillVersions :many
SELECT * FROM skill_versions WHERE key = @key ORDER BY version;

-- Only drafts change; a published version is immutable (see the trigger).
-- name: UpdateSkillDraft :exec
UPDATE skill_versions SET sha256 = @sha256, schema_sha256 = sqlc.narg(schema_sha256)
WHERE key = @key AND version = @version AND status = 'draft';

-- name: PublishSkillVersion :exec
UPDATE skill_versions SET status = 'published', published_at = @published_at
WHERE key = @key AND version = @version AND status = 'draft';

-- name: GetSkillForUpdate :one
SELECT * FROM skills WHERE key = @key FOR UPDATE;

-- name: LatestSkillVersionNumber :one
SELECT COALESCE(max(version), 0)::int AS version FROM skill_versions WHERE key = @key;

-- name: LatestPublishedSkillVersion :one
SELECT * FROM skill_versions WHERE key = @key AND status = 'published' ORDER BY version DESC LIMIT 1;
