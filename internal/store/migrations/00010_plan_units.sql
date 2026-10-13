-- +goose Up
-- Units of development of the plan (each with its complexity, model and
-- effort) and the parts the planner proposes as separate ideas.
ALTER TABLE plan_versions
    ADD COLUMN units             jsonb NOT NULL DEFAULT '[]',
    ADD COLUMN split_suggestions jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE plan_versions
    DROP COLUMN split_suggestions,
    DROP COLUMN units;
