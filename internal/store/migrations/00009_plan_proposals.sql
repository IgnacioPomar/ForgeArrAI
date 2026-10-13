-- +goose Up
-- Title and branch proposed by the planner for the idea. The branch is a
-- slug without prefix or date; the branch of the task is derived from it.
ALTER TABLE plan_versions
    ADD COLUMN proposed_title  text NOT NULL DEFAULT '',
    ADD COLUMN proposed_branch text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE plan_versions
    DROP COLUMN proposed_branch,
    DROP COLUMN proposed_title;
