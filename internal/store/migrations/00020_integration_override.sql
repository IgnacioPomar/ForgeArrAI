-- +goose Up
-- A person integrated an operation whose checks failed ("ignorar e
-- integrar"): who, when and why. The failed checks stay failed in the
-- evidence and in the merge report; this only records the decision.
ALTER TABLE integration_operations
    ADD COLUMN override_by     text NOT NULL DEFAULT '',
    ADD COLUMN override_at     timestamptz,
    ADD COLUMN override_reason text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE integration_operations DROP COLUMN override_reason, DROP COLUMN override_at, DROP COLUMN override_by;
