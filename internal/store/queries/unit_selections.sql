-- name: InsertUnitSelection :exec
INSERT INTO unit_selections (story_id, plan_version, unit_id, position, assessment, selection, status, policy_version, proposed_ignored, created_at, updated_at)
VALUES (@story_id, @plan_version, @unit_id, @position, @assessment, @selection, @status, @policy_version, @proposed_ignored, @created_at, @created_at);

-- name: ListUnitSelections :many
SELECT * FROM unit_selections WHERE story_id = @story_id AND plan_version = @plan_version ORDER BY position, unit_id;

-- name: InsertUnitSelectionEvent :exec
INSERT INTO unit_selection_events (story_id, plan_version, unit_id, kind, author, reason, payload, created_at)
VALUES (@story_id, @plan_version, @unit_id, @kind, @author, @reason, @payload, @created_at);

-- name: ListUnitSelectionEvents :many
SELECT * FROM unit_selection_events WHERE story_id = @story_id AND plan_version = @plan_version ORDER BY id;

-- name: DeleteUnitSelectionEventsByStory :exec
DELETE FROM unit_selection_events WHERE story_id = @story_id;

-- name: DeleteUnitSelectionsByStory :exec
DELETE FROM unit_selections WHERE story_id = @story_id;

-- name: SetPlanSelectionPolicyVersion :exec
UPDATE plan_versions SET selection_policy_version = @selection_policy_version
WHERE story_id = @story_id AND version = @version;

-- name: GetPlanSelectionPolicyVersion :one
SELECT selection_policy_version FROM plan_versions WHERE story_id = @story_id AND version = @version;

-- name: GetUnitSelection :one
SELECT * FROM unit_selections WHERE story_id = @story_id AND plan_version = @plan_version AND unit_id = @unit_id;

-- name: UpdateUnitSelection :exec
UPDATE unit_selections SET selection = @selection, status = @status, policy_version = @policy_version, updated_at = @updated_at
WHERE story_id = @story_id AND plan_version = @plan_version AND unit_id = @unit_id;

-- name: UpdatePlanVersionUnits :exec
UPDATE plan_versions SET units = @units WHERE story_id = @story_id AND version = @version;
