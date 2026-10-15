-- +goose Up
-- The cleanup of an archived idea is queued as a work item of its own on the
-- runner that holds its repository. operation_id is the latest cleanup
-- queued (also the id of its work item and of its merge report operation);
-- empty while the cleanup is pending and not queued yet, error then says what
-- it waits for. attempts counts the cleanups queued for the idea.
ALTER TABLE idea_cleanups
    ADD COLUMN operation_id text NOT NULL DEFAULT '',
    ADD COLUMN runner_id text NOT NULL DEFAULT '',
    ADD COLUMN attempts integer NOT NULL DEFAULT 0;
CREATE INDEX idea_cleanups_operation ON idea_cleanups (operation_id) WHERE operation_id <> '';

-- +goose Down
DROP INDEX idea_cleanups_operation;
ALTER TABLE idea_cleanups DROP COLUMN attempts, DROP COLUMN runner_id, DROP COLUMN operation_id;
