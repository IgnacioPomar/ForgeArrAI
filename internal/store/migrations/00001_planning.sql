-- +goose Up

-- Work queue (work.Store on PostgreSQL). seq keeps insertion order between
-- items available at the same instant.
CREATE TABLE work_items (
    id                 text PRIMARY KEY,
    seq                bigserial NOT NULL,
    phase_step_id      text NOT NULL DEFAULT '',
    kind               text NOT NULL,
    status             text NOT NULL CHECK (status IN ('READY', 'LEASED', 'DONE', 'FAILED')),
    runner_id          text NOT NULL DEFAULT '',
    lease_expires_at   timestamptz,
    available_at       timestamptz NOT NULL,
    input_git_commit   text NOT NULL DEFAULT '',
    attempt_count      integer NOT NULL DEFAULT 0,
    max_attempts       integer NOT NULL DEFAULT 0,
    output_schema      jsonb NOT NULL DEFAULT '{}',
    affinity_runner_id text NOT NULL DEFAULT '',
    capability         text NOT NULL DEFAULT '',
    cancel_requested   boolean NOT NULL DEFAULT false,
    payload            jsonb,
    created_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX work_items_claimable ON work_items (available_at, seq) WHERE status IN ('READY', 'LEASED');

CREATE TABLE work_results (
    work_item_id    text NOT NULL REFERENCES work_items (id),
    idempotency_key text NOT NULL,
    result_version  integer NOT NULL,
    output          jsonb NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (work_item_id, idempotency_key),
    UNIQUE (work_item_id, result_version)
);

-- Runners seen by next-action and the capabilities they announced.
CREATE TABLE runners (
    id           text PRIMARY KEY,
    capabilities text[] NOT NULL DEFAULT '{}',
    last_seen_at timestamptz NOT NULL
);

-- Content-addressed prompts and schemas used by runs. A run keeps the hash;
-- the content stays here even when the file in the repository changes.
CREATE TABLE prompt_blobs (
    sha256     text PRIMARY KEY,
    name       text NOT NULL,
    content    text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ideas (
    id                    text PRIMARY KEY,
    title                 text NOT NULL,
    status                text NOT NULL,
    status_reason         text NOT NULL DEFAULT '',
    repo_path             text NOT NULL DEFAULT '',
    branch                text NOT NULL DEFAULT '',
    base_commit           text NOT NULL DEFAULT '',
    branch_head           text NOT NULL DEFAULT '',
    model                 text NOT NULL,
    review_model          text NOT NULL DEFAULT '',
    round_mode            text NOT NULL CHECK (round_mode IN ('resume', 'stateless')),
    max_rounds            integer NOT NULL CHECK (max_rounds > 0),
    current_version       integer NOT NULL DEFAULT 1,
    session_id            text NOT NULL DEFAULT '',
    approved_plan_version integer,
    approved_at           timestamptz,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);

-- Immutable versions of the idea text.
CREATE TABLE idea_versions (
    idea_id    text NOT NULL REFERENCES ideas (id),
    version    integer NOT NULL,
    body_md    text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (idea_id, version)
);

-- One execution of an agent (planner round or adversarial review) with
-- everything needed to analyse it later.
CREATE TABLE runs (
    id               text PRIMARY KEY,
    idea_id          text NOT NULL REFERENCES ideas (id),
    kind             text NOT NULL CHECK (kind IN ('plan', 'review')),
    round            integer NOT NULL,
    work_item_id     text NOT NULL UNIQUE REFERENCES work_items (id),
    request_key      text,
    status           text NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    provider         text NOT NULL,
    model            text NOT NULL DEFAULT '',
    mode             text NOT NULL DEFAULT '',
    idea_version     integer NOT NULL,
    plan_version     integer,
    prompt_sha256    text NOT NULL REFERENCES prompt_blobs (sha256),
    schema_sha256    text NOT NULL REFERENCES prompt_blobs (sha256),
    input            jsonb NOT NULL,
    runner_id        text NOT NULL DEFAULT '',
    attempt          integer NOT NULL DEFAULT 0,
    session_id       text NOT NULL DEFAULT '',
    mode_used        text NOT NULL DEFAULT '',
    fallback         text NOT NULL DEFAULT '',
    base_commit      text NOT NULL DEFAULT '',
    branch_head      text NOT NULL DEFAULT '',
    cost_usd         double precision,
    duration_ms      bigint,
    num_turns        integer,
    usage            jsonb,
    model_usage      jsonb,
    models_used      text[] NOT NULL DEFAULT '{}',
    subagents        jsonb,
    output           jsonb,
    error_kind       text NOT NULL DEFAULT '',
    message          text NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now(),
    started_at       timestamptz,
    ended_at         timestamptz,
    UNIQUE (idea_id, request_key)
);
CREATE INDEX runs_idea ON runs (idea_id, created_at);

-- Raw transcript lines (stream-json of the agent CLI) published by the runner.
CREATE TABLE run_events (
    run_id   text NOT NULL REFERENCES runs (id),
    attempt  integer NOT NULL,
    seq      integer NOT NULL,
    ts       timestamptz NOT NULL,
    stream   text NOT NULL,
    line     text NOT NULL,
    id       bigserial NOT NULL,
    PRIMARY KEY (run_id, attempt, seq)
);
CREATE INDEX run_events_order ON run_events (run_id, id);

-- The plan produced by each round. version = round.
CREATE TABLE plan_versions (
    idea_id      text NOT NULL REFERENCES ideas (id),
    version      integer NOT NULL,
    run_id       text NOT NULL REFERENCES runs (id),
    status       text NOT NULL CHECK (status IN ('needs_answers', 'plan_ready')),
    forced_ready boolean NOT NULL DEFAULT false,
    summary      text NOT NULL,
    plan_md      text NOT NULL,
    assumptions  jsonb NOT NULL DEFAULT '[]',
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (idea_id, version)
);

-- Questions as asked in each round (immutable). The key is stable across
-- rounds; the current status is derived from rounds and answers.
CREATE TABLE questions (
    idea_id         text NOT NULL REFERENCES ideas (id),
    round           integer NOT NULL,
    key             text NOT NULL,
    text            text NOT NULL,
    why             text NOT NULL DEFAULT '',
    options         jsonb NOT NULL DEFAULT '[]',
    recommended     text NOT NULL DEFAULT '',
    allow_free_text boolean NOT NULL DEFAULT false,
    multi_select    boolean NOT NULL DEFAULT false,
    blocking        boolean NOT NULL DEFAULT false,
    PRIMARY KEY (idea_id, round, key),
    FOREIGN KEY (idea_id, round) REFERENCES plan_versions (idea_id, version)
);

-- Answers to the question asked in a round. Immutable: a new answer to the
-- same question is a new row; the latest one counts. assumed marks the
-- default recorded when a round started without an answer.
CREATE TABLE answers (
    id            bigserial PRIMARY KEY,
    idea_id       text NOT NULL,
    round         integer NOT NULL,
    question_key  text NOT NULL,
    selected      text[] NOT NULL DEFAULT '{}',
    free_text     text NOT NULL DEFAULT '',
    assumed       boolean NOT NULL DEFAULT false,
    used_in_round integer,
    created_at    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (idea_id, round, question_key) REFERENCES questions (idea_id, round, key)
);
CREATE INDEX answers_question ON answers (idea_id, question_key, id);

CREATE TABLE reviews (
    id           text PRIMARY KEY,
    idea_id      text NOT NULL REFERENCES ideas (id),
    plan_version integer NOT NULL,
    run_id       text NOT NULL UNIQUE REFERENCES runs (id),
    summary      text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (idea_id, plan_version) REFERENCES plan_versions (idea_id, version)
);

CREATE TABLE findings (
    id            text PRIMARY KEY,
    review_id     text NOT NULL REFERENCES reviews (id),
    idea_id       text NOT NULL REFERENCES ideas (id),
    key           text NOT NULL,
    severity      text NOT NULL,
    plan_section  text NOT NULL DEFAULT '',
    title         text NOT NULL,
    detail        text NOT NULL DEFAULT '',
    suggestion    text NOT NULL DEFAULT '',
    triage        text NOT NULL DEFAULT 'pending' CHECK (triage IN ('pending', 'accepted', 'rejected', 'sent_to_planner')),
    triage_note   text NOT NULL DEFAULT '',
    triaged_at    timestamptz,
    sent_in_round integer
);
CREATE INDEX findings_review ON findings (review_id);

-- +goose Down
DROP TABLE findings;
DROP TABLE reviews;
DROP TABLE answers;
DROP TABLE questions;
DROP TABLE plan_versions;
DROP TABLE run_events;
DROP TABLE runs;
DROP TABLE idea_versions;
DROP TABLE ideas;
DROP TABLE prompt_blobs;
DROP TABLE runners;
DROP TABLE work_results;
DROP TABLE work_items;
