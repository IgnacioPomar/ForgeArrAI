-- +goose Up
-- Implementation of approved plans: the idea follows its implementation
-- (IMPLEMENTING, DELIVERED, IMPLEMENTATION_FAILED), is archived when
-- delivered, and every implementation is a run with its transcript and a
-- report.
ALTER TABLE ideas ADD COLUMN archived_at timestamptz;
ALTER TABLE ideas ADD COLUMN last_run_id text NOT NULL DEFAULT '';
CREATE INDEX ideas_archived_status ON ideas (archived_at, status);

ALTER TABLE runs DROP CONSTRAINT runs_kind_check;
ALTER TABLE runs ADD CONSTRAINT runs_kind_check CHECK (kind IN ('plan', 'review', 'implementation'));
-- The development task an implementation run follows; its work_item_id is
-- the first item of the task.
ALTER TABLE runs ADD COLUMN task_id text NOT NULL DEFAULT '';
CREATE INDEX runs_task ON runs (task_id) WHERE task_id <> '';
CREATE INDEX runs_kind_created ON runs (kind, created_at);

-- An implementation run spans several work items (implement, fixes), each
-- with its own attempts and sequence numbers.
ALTER TABLE run_events ADD COLUMN work_item_id text NOT NULL DEFAULT '';
ALTER TABLE run_events DROP CONSTRAINT run_events_pkey;
ALTER TABLE run_events ADD PRIMARY KEY (run_id, work_item_id, attempt, seq);

-- One report per implementation run, delivered or failed. Immutable.
CREATE TABLE implementation_reports (
    id         text PRIMARY KEY,
    idea_id    text NOT NULL REFERENCES ideas (id),
    run_id     text NOT NULL UNIQUE REFERENCES runs (id),
    outcome    text NOT NULL CHECK (outcome IN ('delivered', 'failed')),
    content_md text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX implementation_reports_idea ON implementation_reports (idea_id, created_at);

-- Ideas whose task already ended or is running follow it. Delivered ones
-- are archived on the date of the delivery (the last change of the task).
UPDATE ideas i SET status = 'DELIVERED', archived_at = COALESCE(t.updated_at, now())
FROM tasks t
WHERE t.id = i.execution_task_id AND i.status = 'APPROVED' AND t.view->>'status' IN ('DELIVERED', 'TESTS_GREEN');
UPDATE ideas i SET status = 'IMPLEMENTING'
FROM tasks t
WHERE t.id = i.execution_task_id AND i.status = 'APPROVED' AND t.view->>'status' IN ('IMPLEMENTING', 'TESTING', 'CORRECTING');
UPDATE ideas i SET status = 'IMPLEMENTATION_FAILED', status_reason = COALESCE(t.view->>'blocked_reason', '')
FROM tasks t
WHERE t.id = i.execution_task_id AND i.status = 'APPROVED' AND (t.view->>'status' LIKE 'BLOCKED%' OR t.view->>'status' = 'TESTS_FAILED');

-- +goose Down
UPDATE ideas SET status = 'APPROVED', status_reason = '' WHERE status IN ('IMPLEMENTING', 'DELIVERED', 'IMPLEMENTATION_FAILED');
DROP TABLE implementation_reports;
DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE kind = 'implementation');
ALTER TABLE run_events DROP CONSTRAINT run_events_pkey;
ALTER TABLE run_events ADD PRIMARY KEY (run_id, attempt, seq);
ALTER TABLE run_events DROP COLUMN work_item_id;
DELETE FROM runs WHERE kind = 'implementation';
DROP INDEX runs_kind_created;
DROP INDEX runs_task;
ALTER TABLE runs DROP COLUMN task_id;
ALTER TABLE runs DROP CONSTRAINT runs_kind_check;
ALTER TABLE runs ADD CONSTRAINT runs_kind_check CHECK (kind IN ('plan', 'review'));
DROP INDEX ideas_archived_status;
ALTER TABLE ideas DROP COLUMN last_run_id;
ALTER TABLE ideas DROP COLUMN archived_at;
