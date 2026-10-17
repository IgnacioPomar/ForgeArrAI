-- +goose Up
-- The sync of the target into the branch of an idea, before a correction
-- unit starts, has a merge report of its own.
ALTER TABLE merge_reports DROP CONSTRAINT merge_reports_operation_check;
ALTER TABLE merge_reports ADD CONSTRAINT merge_reports_operation_check
    CHECK (operation IN ('publish_unit', 'repair', 'integration', 'cleanup', 'sync_target'));

-- +goose Down
DELETE FROM merge_reports WHERE operation = 'sync_target';
ALTER TABLE merge_reports DROP CONSTRAINT merge_reports_operation_check;
ALTER TABLE merge_reports ADD CONSTRAINT merge_reports_operation_check
    CHECK (operation IN ('publish_unit', 'repair', 'integration', 'cleanup'));
