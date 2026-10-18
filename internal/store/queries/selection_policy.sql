-- name: LockSelectionPolicy :one
SELECT * FROM selection_policies WHERE id = 'global' FOR UPDATE;

-- name: InsertSelectionPolicyVersion :exec
INSERT INTO selection_policy_versions (policy_id, version, status, policy_json, created_by, created_at, published_by, published_at)
VALUES ('global', @version, @status, @policy_json, @created_by, @created_at, @published_by, sqlc.narg(published_at));

-- name: GetDraftSelectionPolicy :one
SELECT * FROM selection_policy_versions WHERE policy_id = 'global' AND status = 'draft';

-- name: GetSelectionPolicyVersion :one
SELECT * FROM selection_policy_versions WHERE policy_id = 'global' AND version = @version;

-- name: LatestPublishedSelectionPolicy :one
SELECT * FROM selection_policy_versions WHERE policy_id = 'global' AND status = 'published' ORDER BY version DESC LIMIT 1;

-- name: ListSelectionPolicyVersions :many
SELECT * FROM selection_policy_versions WHERE policy_id = 'global' ORDER BY version DESC;

-- name: MaxSelectionPolicyVersion :one
SELECT COALESCE(max(version), 0)::integer FROM selection_policy_versions WHERE policy_id = 'global';

-- Only drafts change; a published version is immutable (see the trigger).
-- name: UpdateSelectionPolicyDraft :exec
UPDATE selection_policy_versions SET policy_json = @policy_json, created_by = @created_by
WHERE policy_id = 'global' AND version = @version AND status = 'draft';

-- name: PublishSelectionPolicyVersion :exec
UPDATE selection_policy_versions SET status = 'published', published_by = @published_by, published_at = @published_at
WHERE policy_id = 'global' AND version = @version AND status = 'draft';

-- name: DeleteSelectionPolicyDraft :exec
DELETE FROM selection_policy_versions WHERE policy_id = 'global' AND status = 'draft';
