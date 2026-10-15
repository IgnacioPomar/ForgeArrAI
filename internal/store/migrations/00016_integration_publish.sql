-- +goose Up
-- The publication of the candidate of an integration operation is a request
-- of its own, with its own idempotency key: repeated, it returns the
-- operation as it stands. It is empty until the candidate is published, and
-- again when a publication could not start.
ALTER TABLE integration_operations ADD COLUMN publish_key text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE integration_operations DROP COLUMN publish_key;
