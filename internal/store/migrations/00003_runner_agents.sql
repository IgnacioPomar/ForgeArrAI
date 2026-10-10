-- +goose Up
-- Agent CLIs (name, version, models) a runner announced.
ALTER TABLE runners ADD COLUMN agents jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE runners DROP COLUMN agents;
