-- +goose Up
-- Selections of the units of a plan version: the assessment delivered by the
-- planner and the model, effort and budget the server computed from it with
-- the active selection policy. The planner never chooses the model.

CREATE TABLE unit_selections (
    idea_id          text NOT NULL,
    plan_version     integer NOT NULL,
    unit_id          text NOT NULL,
    position         integer NOT NULL DEFAULT 0,
    -- The assessment of the planner as delivered; null for a unit without one.
    assessment       jsonb,
    selection        jsonb NOT NULL,
    status           text NOT NULL CHECK (status IN ('ready', 'unscored', 'invalid', 'exception_pending', 'exception_rejected', 'legacy')),
    policy_version   integer NOT NULL DEFAULT 0,
    -- A model or effort proposed by the planner, ignored by the server.
    proposed_ignored jsonb,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (idea_id, plan_version, unit_id),
    FOREIGN KEY (idea_id, plan_version) REFERENCES plan_versions (idea_id, version)
);

-- Audit of a unit selection: its assessment by the planner, score edits and
-- exception decisions, with author and reason.
CREATE TABLE unit_selection_events (
    id           bigserial PRIMARY KEY,
    idea_id      text NOT NULL,
    plan_version integer NOT NULL,
    unit_id      text NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('assessed', 'score_edited', 'exception_decided')),
    author       text NOT NULL,
    reason       text NOT NULL DEFAULT '',
    payload      jsonb NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (idea_id, plan_version, unit_id) REFERENCES unit_selections (idea_id, plan_version, unit_id)
);
CREATE INDEX unit_selection_events_unit ON unit_selection_events (idea_id, plan_version, unit_id, id);

-- The version of the selection policy a plan version was assessed with when
-- it arrived (0 when none was published); NULL for plans that predate the
-- policy, which follow the legacy rules.
ALTER TABLE plan_versions ADD COLUMN selection_policy_version integer;

-- +goose Down
ALTER TABLE plan_versions DROP COLUMN selection_policy_version;
DROP TABLE unit_selection_events;
DROP TABLE unit_selections;
