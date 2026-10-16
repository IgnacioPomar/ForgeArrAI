-- name: InsertUnitSelection :exec
INSERT INTO unit_selections (idea_id, plan_version, unit_id, position, assessment, selection, status, policy_version, proposed_ignored, created_at, updated_at)
VALUES (@idea_id, @plan_version, @unit_id, @position, @assessment, @selection, @status, @policy_version, @proposed_ignored, @created_at, @created_at);

-- name: ListUnitSelections :many
SELECT * FROM unit_selections WHERE idea_id = @idea_id AND plan_version = @plan_version ORDER BY position, unit_id;

-- name: InsertUnitSelectionEvent :exec
INSERT INTO unit_selection_events (idea_id, plan_version, unit_id, kind, author, reason, payload, created_at)
VALUES (@idea_id, @plan_version, @unit_id, @kind, @author, @reason, @payload, @created_at);

-- name: ListUnitSelectionEvents :many
SELECT * FROM unit_selection_events WHERE idea_id = @idea_id AND plan_version = @plan_version ORDER BY id;

-- name: DeleteUnitSelectionEventsByIdea :exec
DELETE FROM unit_selection_events WHERE idea_id = @idea_id;

-- name: DeleteUnitSelectionsByIdea :exec
DELETE FROM unit_selections WHERE idea_id = @idea_id;

-- name: SetPlanSelectionPolicyVersion :exec
UPDATE plan_versions SET selection_policy_version = @selection_policy_version
WHERE idea_id = @idea_id AND version = @version;

-- name: GetPlanSelectionPolicyVersion :one
SELECT selection_policy_version FROM plan_versions WHERE idea_id = @idea_id AND version = @version;

-- name: GetUnitSelection :one
SELECT * FROM unit_selections WHERE idea_id = @idea_id AND plan_version = @plan_version AND unit_id = @unit_id;

-- name: UpdateUnitSelection :exec
UPDATE unit_selections SET selection = @selection, status = @status, policy_version = @policy_version, updated_at = @updated_at
WHERE idea_id = @idea_id AND plan_version = @plan_version AND unit_id = @unit_id;

-- name: UpdatePlanVersionUnits :exec
UPDATE plan_versions SET units = @units WHERE idea_id = @idea_id AND version = @version;
