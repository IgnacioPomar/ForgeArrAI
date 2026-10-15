-- +goose Up
-- Branch per idea and per unit, explicit integration (merge --no-ff) and
-- clean local copy. The lifecycle of a task lives in its JSON document
-- (tasks.req/view); these tables hold what the server must query and
-- reconcile with git: the branches, the integration operations, their
-- reports and the cleanup.

-- forge/<slug> of an idea, one row per generation (a redesign that restarts
-- the plan opens the next one and supersedes the previous). Name is the
-- effective branch name; it is unique while the branch exists in the
-- repository. The lease serializes the publication of units and the
-- advance of the branch (lease_owner is empty when free).
CREATE TABLE idea_branches (
    id               text PRIMARY KEY,
    idea_id          text NOT NULL REFERENCES ideas (id),
    task_id          text NOT NULL DEFAULT '',
    generation       integer NOT NULL CHECK (generation >= 1),
    name             text NOT NULL CHECK (name <> ''),
    target           text NOT NULL CHECK (target <> ''),
    base_sha         text NOT NULL,
    tip_sha          text NOT NULL,
    status           text NOT NULL CHECK (status IN ('active', 'ready', 'integrated', 'superseded', 'abandoned', 'cleaned')),
    lease_owner      text NOT NULL DEFAULT '',
    lease_expires_at timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (idea_id, generation)
);
CREATE UNIQUE INDEX idea_branches_name ON idea_branches (name) WHERE status <> 'cleaned';
CREATE INDEX idea_branches_task ON idea_branches (task_id) WHERE task_id <> '';

-- agent_<yyyymmddThhmmss> branch of a unit. private_ref keeps the tip of
-- the unit under refs/forge/ideas/<idea>/units/<op> after the branch is
-- removed. A unit is published at most once per source tip.
CREATE TABLE unit_branches (
    id             text PRIMARY KEY,
    idea_branch_id text NOT NULL REFERENCES idea_branches (id),
    task_id        text NOT NULL,
    unit_id        text NOT NULL,
    name           text NOT NULL CHECK (name <> ''),
    base_sha       text NOT NULL,
    tip_sha        text NOT NULL DEFAULT '',
    squash_commit  text NOT NULL DEFAULT '',
    private_ref    text NOT NULL DEFAULT '',
    status         text NOT NULL CHECK (status IN ('active', 'published', 'no_changes', 'discarded', 'cleaned')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX unit_branches_name ON unit_branches (name) WHERE status <> 'cleaned';
CREATE INDEX unit_branches_idea_branch ON unit_branches (idea_branch_id, created_at);
CREATE INDEX unit_branches_task_unit ON unit_branches (task_id, unit_id);

-- Integration of an idea into its target branch. checkpoint is the last
-- step reached (candidate_created, checked, ref_advanced, completed) and
-- revision grows with every change, so publish can state the one it saw.
-- At most one operation of an idea is in flight; the idempotency key makes
-- a repeated request return the same operation.
CREATE TABLE integration_operations (
    id              text PRIMARY KEY,
    idea_id         text NOT NULL REFERENCES ideas (id),
    idea_branch_id  text NOT NULL REFERENCES idea_branches (id),
    strategy        text NOT NULL CHECK (strategy IN ('merge_no_ff')),
    target          text NOT NULL CHECK (target <> ''),
    idea_tip        text NOT NULL,
    target_tip      text NOT NULL,
    candidate_ref   text NOT NULL DEFAULT '',
    candidate_sha   text NOT NULL DEFAULT '',
    result_sha      text NOT NULL DEFAULT '',
    status          text NOT NULL CHECK (status IN ('preparing', 'resolving', 'ready', 'publishing',
                                                    'integrated', 'no_changes', 'stale', 'cancelled', 'failed')),
    checkpoint      text NOT NULL DEFAULT '' CHECK (checkpoint IN ('', 'candidate_created', 'checked', 'ref_advanced', 'completed')),
    revision        integer NOT NULL DEFAULT 1,
    idempotency_key text NOT NULL DEFAULT '',
    reason          text NOT NULL DEFAULT '',
    merge_report_id text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    completed_at    timestamptz
);
CREATE UNIQUE INDEX integration_operations_in_flight ON integration_operations (idea_id)
    WHERE status IN ('preparing', 'resolving', 'ready', 'publishing');
CREATE UNIQUE INDEX integration_operations_idempotency ON integration_operations (idea_id, idempotency_key)
    WHERE idempotency_key <> '';
CREATE INDEX integration_operations_idea ON integration_operations (idea_id, created_at);

-- One report per operation on the branches of an idea (squash, repair,
-- integration, cleanup), also when it failed, was cancelled, went stale or
-- changed nothing. Provisional while the operation runs; final and
-- immutable afterwards (finalized_at is set exactly when it is final).
CREATE TABLE merge_reports (
    id           text PRIMARY KEY,
    idea_id      text NOT NULL REFERENCES ideas (id),
    task_id      text NOT NULL DEFAULT '',
    operation    text NOT NULL CHECK (operation IN ('publish_unit', 'repair', 'integration', 'cleanup')),
    operation_id text NOT NULL,
    status       text NOT NULL CHECK (status IN ('provisional', 'final')),
    outcome      text NOT NULL DEFAULT '',
    report_id    text REFERENCES implementation_reports (id),
    content      jsonb NOT NULL DEFAULT '{}',
    content_md   text NOT NULL DEFAULT '',
    narrative    text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    finalized_at timestamptz,
    UNIQUE (operation, operation_id),
    CHECK ((status = 'final') = (finalized_at IS NOT NULL))
);
CREATE INDEX merge_reports_idea ON merge_reports (idea_id, created_at);

-- Cleanup of the local copy of an archived idea (worktrees, branches and
-- references no longer needed). One row per idea; idempotent.
CREATE TABLE idea_cleanups (
    idea_id    text PRIMARY KEY REFERENCES ideas (id),
    state      text NOT NULL CHECK (state IN ('pending', 'done', 'failed')),
    error      text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Who switched the urgent skip of the publish_unit checks on or off a
-- task, and when. The current value is in the task; this is its history.
CREATE TABLE task_urgent_skips (
    id         bigserial PRIMARY KEY,
    task_id    text NOT NULL,
    enabled    boolean NOT NULL,
    actor      text NOT NULL DEFAULT '',
    reason     text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX task_urgent_skips_task ON task_urgent_skips (task_id, id);

-- +goose Down
DROP TABLE task_urgent_skips;
DROP TABLE idea_cleanups;
DROP TABLE merge_reports;
DROP TABLE integration_operations;
DROP TABLE unit_branches;
DROP TABLE idea_branches;
