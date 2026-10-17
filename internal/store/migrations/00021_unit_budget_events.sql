-- +goose Up
-- Budget events of the units of a task: thresholds reached, pauses because
-- the budget ran out, extensions granted by people and models used outside
-- the selection. The task keeps them in its view; this table indexes them
-- for the audit and the calibration of the policy. Costs are the estimate
-- reported by the CLI, not the billed amount.

CREATE TABLE unit_budget_events (
    task_id       text NOT NULL REFERENCES tasks (id),
    seq           integer NOT NULL CHECK (seq > 0),
    idea_id       text NOT NULL DEFAULT '',
    unit_id       text NOT NULL,
    kind          text NOT NULL CHECK (kind IN ('threshold', 'paused', 'extended', 'violation')),
    dimension     text NOT NULL DEFAULT '' CHECK (dimension IN ('', 'cost', 'time')),
    threshold     double precision NOT NULL DEFAULT 0,
    spent_usd     double precision NOT NULL DEFAULT 0,
    limit_usd     double precision NOT NULL DEFAULT 0,
    elapsed_ms    bigint NOT NULL DEFAULT 0,
    limit_minutes integer NOT NULL DEFAULT 0,
    author        text NOT NULL DEFAULT '',
    -- The whole event (contracts.UnitBudgetEvent).
    payload       jsonb NOT NULL,
    created_at    timestamptz NOT NULL,
    PRIMARY KEY (task_id, seq)
);
CREATE INDEX unit_budget_events_idea ON unit_budget_events (idea_id, unit_id, task_id, seq);

-- +goose Down
DROP TABLE unit_budget_events;
