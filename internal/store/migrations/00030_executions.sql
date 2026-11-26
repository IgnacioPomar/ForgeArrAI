-- +goose Up
-- The development run of a story is an execution, not a task: the name
-- "task" is taken by the planned work items. Renames only: tables, columns,
-- indexes and constraints keep their data. The JSON documents req, view and
-- attempts are not touched.
ALTER TABLE tasks RENAME TO executions;
ALTER TABLE executions RENAME COLUMN executions TO attempts;
ALTER INDEX tasks_pkey RENAME TO executions_pkey;

ALTER TABLE ideas RENAME COLUMN execution_task_id TO execution_id;

ALTER TABLE runs RENAME COLUMN task_id TO execution_id;
ALTER INDEX runs_task RENAME TO runs_execution;

ALTER TABLE idea_branches RENAME COLUMN task_id TO execution_id;
ALTER INDEX idea_branches_task RENAME TO idea_branches_execution;

ALTER TABLE unit_branches RENAME COLUMN task_id TO execution_id;
ALTER INDEX unit_branches_task_unit RENAME TO unit_branches_execution_unit;

ALTER TABLE merge_reports RENAME COLUMN task_id TO execution_id;

ALTER TABLE task_urgent_skips RENAME TO execution_urgent_skips;
ALTER TABLE execution_urgent_skips RENAME COLUMN task_id TO execution_id;
ALTER SEQUENCE task_urgent_skips_id_seq RENAME TO execution_urgent_skips_id_seq;
ALTER INDEX task_urgent_skips_pkey RENAME TO execution_urgent_skips_pkey;
ALTER INDEX task_urgent_skips_task RENAME TO execution_urgent_skips_execution;

ALTER TABLE unit_budget_events RENAME COLUMN task_id TO execution_id;
ALTER TABLE unit_budget_events RENAME CONSTRAINT unit_budget_events_task_id_fkey TO unit_budget_events_execution_id_fkey;

ALTER TABLE step_attempts RENAME COLUMN task_id TO execution_id;
ALTER INDEX step_attempts_task RENAME TO step_attempts_execution;

ALTER TABLE llm_calls RENAME COLUMN task_id TO execution_id;
ALTER INDEX llm_calls_task RENAME TO llm_calls_execution;

ALTER TABLE command_runs RENAME COLUMN task_id TO execution_id;
ALTER INDEX command_runs_task RENAME TO command_runs_execution;

-- +goose Down
ALTER INDEX command_runs_execution RENAME TO command_runs_task;
ALTER TABLE command_runs RENAME COLUMN execution_id TO task_id;

ALTER INDEX llm_calls_execution RENAME TO llm_calls_task;
ALTER TABLE llm_calls RENAME COLUMN execution_id TO task_id;

ALTER INDEX step_attempts_execution RENAME TO step_attempts_task;
ALTER TABLE step_attempts RENAME COLUMN execution_id TO task_id;

ALTER TABLE unit_budget_events RENAME CONSTRAINT unit_budget_events_execution_id_fkey TO unit_budget_events_task_id_fkey;
ALTER TABLE unit_budget_events RENAME COLUMN execution_id TO task_id;

ALTER INDEX execution_urgent_skips_execution RENAME TO task_urgent_skips_task;
ALTER INDEX execution_urgent_skips_pkey RENAME TO task_urgent_skips_pkey;
ALTER SEQUENCE execution_urgent_skips_id_seq RENAME TO task_urgent_skips_id_seq;
ALTER TABLE execution_urgent_skips RENAME COLUMN execution_id TO task_id;
ALTER TABLE execution_urgent_skips RENAME TO task_urgent_skips;

ALTER TABLE merge_reports RENAME COLUMN execution_id TO task_id;

ALTER INDEX unit_branches_execution_unit RENAME TO unit_branches_task_unit;
ALTER TABLE unit_branches RENAME COLUMN execution_id TO task_id;

ALTER INDEX idea_branches_execution RENAME TO idea_branches_task;
ALTER TABLE idea_branches RENAME COLUMN execution_id TO task_id;

ALTER INDEX runs_execution RENAME TO runs_task;
ALTER TABLE runs RENAME COLUMN execution_id TO task_id;

ALTER TABLE ideas RENAME COLUMN execution_id TO execution_task_id;

ALTER INDEX executions_pkey RENAME TO tasks_pkey;
ALTER TABLE executions RENAME COLUMN attempts TO executions;
ALTER TABLE executions RENAME TO tasks;
