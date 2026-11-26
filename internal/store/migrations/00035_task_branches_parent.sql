-- +goose Up
-- A Task split into Subtasks has a branch of its own, <story branch>-task-<id>,
-- that receives the squash of each Subtask and is merged --no-ff into the
-- story. task_branches records both: kind 'task' is the branch of the Task
-- (task_id is the Task), kind 'leaf' the agent_ branch of a leaf that runs (a
-- task without Subtasks, or a Subtask, whose parent_task_id is its Task).
-- Additive: the rows that exist are leaves without a parent.
ALTER TABLE task_branches ADD COLUMN parent_task_id text NOT NULL DEFAULT '';
ALTER TABLE task_branches ADD COLUMN kind text NOT NULL DEFAULT 'leaf' CHECK (kind IN ('leaf', 'task'));
CREATE INDEX task_branches_parent ON task_branches (execution_id, parent_task_id) WHERE parent_task_id <> '';

-- +goose Down
DROP INDEX task_branches_parent;
ALTER TABLE task_branches DROP COLUMN kind;
ALTER TABLE task_branches DROP COLUMN parent_task_id;
