-- +goose Up
-- Development tasks of the circuit (implement, tests, corrections). req, view
-- and executions are the JSON documents the circuit rebuilds itself from.
CREATE TABLE tasks (
    id          text PRIMARY KEY,
    idea_id     text NOT NULL DEFAULT '',
    req         jsonb NOT NULL,
    view        jsonb NOT NULL,
    executions  jsonb NOT NULL DEFAULT '[]',
    created_at  timestamptz NOT NULL,
    updated_at  timestamptz NOT NULL
);

-- The task that implements the approved plan of an idea.
ALTER TABLE ideas ADD COLUMN execution_task_id text NOT NULL DEFAULT '';
ALTER TABLE ideas ADD COLUMN execution_model text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ideas DROP COLUMN execution_model;
ALTER TABLE ideas DROP COLUMN execution_task_id;
DROP TABLE tasks;
