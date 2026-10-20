-- +goose Up
-- Traceability of the platform. Every invocation of a model is one row of
-- llm_calls (elaboration turn, plan, review, executor, adversary, resolver),
-- with the same shape for all of them, and every execution of a tool step is
-- one row of command_runs, linked to its step attempt. The rows are written by
-- the server when it accepts a result or a failure, once per lease of the work
-- item (the unique key makes a resend idempotent). The rows point to the
-- records they summarize (run, step attempt, prompt blob) instead of copying
-- them; input_refs holds the ids, versions and hashes of what the call received.
--
-- Tokens come in two sources kept apart: usage and model_usage are what the
-- CLI reported, est_* is the estimate computed by the runner (est_method names
-- the heuristic). Nothing is backfilled: the calls before this migration have
-- no row.

CREATE TABLE llm_calls (
    id                   bigserial PRIMARY KEY,
    idea_id              text NULL,
    task_id              text NOT NULL DEFAULT '',
    run_id               text NOT NULL REFERENCES runs (id),
    step_attempt_id      bigint NULL REFERENCES step_attempts (id),
    work_item_id         text NOT NULL REFERENCES work_items (id),
    lease_attempt        integer NOT NULL CHECK (lease_attempt > 0),
    phase                text NOT NULL CHECK (phase IN ('elaboration', 'plan', 'review', 'implementation', 'integration')),
    role                 text NOT NULL CHECK (role IN ('elaborator', 'planner', 'reviewer', 'executor', 'adversary', 'resolver')),
    step_id              text NOT NULL DEFAULT '',
    unit_id              text NOT NULL DEFAULT '',
    operation_id         text NOT NULL DEFAULT '',
    round                integer NULL,
    provider             text NOT NULL DEFAULT '',
    model                text NOT NULL DEFAULT '',
    models_used          text[] NOT NULL DEFAULT '{}',
    status               text NOT NULL CHECK (status IN ('succeeded', 'failed', 'cancelled')),
    error_kind           text NOT NULL DEFAULT '',
    cost_usd             double precision NULL,
    num_turns            integer NULL,
    duration_ms          bigint NULL,
    started_at           timestamptz NOT NULL,
    ended_at             timestamptz NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    usage                jsonb NULL,
    model_usage          jsonb NULL,
    input_tokens         bigint NULL,
    output_tokens        bigint NULL,
    cache_read_tokens    bigint NULL,
    cache_creation_tokens bigint NULL,
    est_input_tokens     bigint NULL,
    est_output_tokens    bigint NULL,
    est_method           text NOT NULL DEFAULT '',
    prompt_sha256        text NULL REFERENCES prompt_blobs (sha256),
    input_refs           jsonb NOT NULL DEFAULT '{}',
    findings_count       integer NULL,
    UNIQUE (work_item_id, lease_attempt)
);
CREATE INDEX llm_calls_idea ON llm_calls (idea_id, started_at);
CREATE INDEX llm_calls_task ON llm_calls (task_id);
CREATE INDEX llm_calls_run ON llm_calls (run_id);
CREATE INDEX llm_calls_step_attempt ON llm_calls (step_attempt_id);

-- A tool step runs one command per lease. The command, its directory and the
-- commit it targets are kept as they were run; outcome, classification and
-- diagnostic are the ones the runner reported.
CREATE TABLE command_runs (
    id              bigserial PRIMARY KEY,
    idea_id         text NOT NULL,
    task_id         text NOT NULL DEFAULT '',
    run_id          text NOT NULL REFERENCES runs (id),
    step_attempt_id bigint NOT NULL REFERENCES step_attempts (id),
    work_item_id    text NOT NULL REFERENCES work_items (id),
    lease_attempt   integer NOT NULL CHECK (lease_attempt > 0),
    step_id         text NOT NULL DEFAULT '',
    unit_id         text NOT NULL DEFAULT '',
    operation_id    text NOT NULL DEFAULT '',
    command         text NOT NULL,
    dir             text NOT NULL DEFAULT '',
    target_commit   text NOT NULL DEFAULT '',
    exit_code       integer NULL,
    outcome         text NOT NULL,
    classification  text NOT NULL DEFAULT '',
    diagnostic      text NOT NULL DEFAULT '',
    started_at      timestamptz NOT NULL,
    ended_at        timestamptz NULL,
    UNIQUE (work_item_id, lease_attempt)
);
CREATE INDEX command_runs_idea ON command_runs (idea_id, started_at);
CREATE INDEX command_runs_task ON command_runs (task_id);
CREATE INDEX command_runs_step_attempt ON command_runs (step_attempt_id);

-- +goose Down
DROP TABLE command_runs;
DROP TABLE llm_calls;
