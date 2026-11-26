-- +goose Up
-- A task of the plan may be split into subtasks. The selection policy assesses
-- the leaves (a task without subtasks, or each subtask), so a selection row is
-- still one leaf, keyed by its id (unique in the plan version); a subtask
-- records the task it belongs to. A task with subtasks has no row of its own.
-- Additive: null for the rows that exist and for tasks without a parent.
ALTER TABLE task_selections ADD COLUMN parent_task_id text;

-- +goose Down
ALTER TABLE task_selections DROP COLUMN parent_task_id;
