-- +goose Up
-- Questions and findings keep the order in which the agent returned them.
ALTER TABLE questions ADD COLUMN position integer NOT NULL DEFAULT 0;
ALTER TABLE findings ADD COLUMN position integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE findings DROP COLUMN position;
ALTER TABLE questions DROP COLUMN position;
