-- +goose Up
-- Runner registry: devcontainer → working copy → instance → process. A
-- notebook (space) is the "project" of a runner: it matches by the key of
-- its primary source repository, or by the binding of the instance
-- (runner_instances.project_id) set when a runner is absorbed by hand.
CREATE TABLE devcontainers (
    id         uuid PRIMARY KEY,
    first_seen timestamptz NOT NULL,
    last_seen  timestamptz NOT NULL
);

-- An instance lives in a working copy (its id is a file there). Upserted by
-- id on every registration: a rebuilt devcontainer that kept the working
-- copy (bind mount) moves the instance to the new devcontainer.
CREATE TABLE runner_instances (
    id              uuid PRIMARY KEY,
    devcontainer_id uuid NOT NULL REFERENCES devcontainers (id),
    working_copy_id text NOT NULL,
    root_path       text NOT NULL,
    role            text,
    project_id      uuid REFERENCES space (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL
);
CREATE INDEX runner_instances_project ON runner_instances (project_id) WHERE project_id IS NOT NULL;

-- One row per runner process (a new id on every start). project_id is the
-- project resolved at the last registration or heartbeat. A process is
-- offline when ended_at is set (deregistered or replaced) or when its
-- heartbeats stopped; the latter is computed when listing.
CREATE TABLE runner_processes (
    id                uuid PRIMARY KEY,
    instance_id       uuid NOT NULL REFERENCES runner_instances (id) ON DELETE CASCADE,
    project_id        uuid REFERENCES space (id) ON DELETE SET NULL,
    repo_key          text,
    repo              jsonb,
    cwd               text NOT NULL DEFAULT '',
    hostname          text NOT NULL DEFAULT '',
    os                text NOT NULL DEFAULT '',
    version           text NOT NULL DEFAULT '',
    activity          text NOT NULL DEFAULT 'idle' CHECK (activity IN ('idle', 'busy')),
    task              text NOT NULL DEFAULT '',
    branch            text NOT NULL DEFAULT '',
    commit            text NOT NULL DEFAULT '',
    started_at        timestamptz NOT NULL,
    last_heartbeat_at timestamptz NOT NULL,
    ended_at          timestamptz
);
CREATE INDEX runner_processes_instance ON runner_processes (instance_id, started_at DESC);
CREATE INDEX runner_processes_project ON runner_processes (project_id, last_heartbeat_at);
CREATE INDEX runner_processes_live ON runner_processes (last_heartbeat_at) WHERE ended_at IS NULL;

-- +goose Down
DROP TABLE runner_processes;
DROP TABLE runner_instances;
DROP TABLE devcontainers;
