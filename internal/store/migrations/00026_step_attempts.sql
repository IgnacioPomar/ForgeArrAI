-- +goose Up
-- Each attempt of a step of a task has its own identity: the run of the
-- execution, the task, the unit (empty: the final stage, or a step outside
-- any unit), the step, the integration operation (empty: not part of one)
-- and the lease attempt of the work item. The association is fixed when the
-- attempt is registered, from the structured execution of the task, and the
-- transcript lines are read by attempt instead of by the text of the id of
-- the work item. number is the ordinal of the attempt among those of the
-- same step of the same unit of the task.

CREATE TABLE step_attempts (
    id            bigserial PRIMARY KEY,
    run_id        text NOT NULL REFERENCES runs (id),
    task_id       text NOT NULL,
    unit_id       text NOT NULL DEFAULT '',
    step_id       text NOT NULL,
    operation_id  text NOT NULL DEFAULT '',
    work_item_id  text NOT NULL REFERENCES work_items (id),
    lease_attempt integer NOT NULL CHECK (lease_attempt > 0),
    number        integer NOT NULL CHECK (number > 0),
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz,
    UNIQUE (work_item_id, lease_attempt)
);
CREATE INDEX step_attempts_task ON step_attempts (task_id, unit_id, step_id, number);
CREATE INDEX step_attempts_run ON step_attempts (run_id);

-- The lines published before this migration, or by steps that are not part
-- of a task, have no attempt.
ALTER TABLE run_events ADD COLUMN step_attempt_id bigint NULL REFERENCES step_attempts (id);
CREATE INDEX run_events_step_attempt ON run_events (step_attempt_id, id);

-- +goose Down
DROP INDEX run_events_step_attempt;
ALTER TABLE run_events DROP COLUMN step_attempt_id;
DROP TABLE step_attempts;
