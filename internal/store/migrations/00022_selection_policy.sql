-- +goose Up
-- Selection policy: the single global, versioned policy that turns the scores
-- of a unit into a model, an effort and a budget. Same lifecycle as flows:
-- one draft at most, published versions are immutable.

CREATE TABLE selection_policies (
    id         text PRIMARY KEY CHECK (id = 'global'),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE selection_policy_versions (
    policy_id    text NOT NULL REFERENCES selection_policies (id) ON DELETE RESTRICT,
    version      integer NOT NULL CHECK (version > 0),
    status       text NOT NULL CHECK (status IN ('draft', 'published')),
    policy_json  jsonb NOT NULL,
    created_by   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    published_by text NOT NULL DEFAULT '',
    published_at timestamptz,
    CHECK ((status = 'published') = (published_at IS NOT NULL)),
    PRIMARY KEY (policy_id, version)
);
CREATE UNIQUE INDEX selection_policy_versions_draft ON selection_policy_versions (policy_id) WHERE status = 'draft';

CREATE TRIGGER selection_policy_versions_immutable BEFORE UPDATE OR DELETE ON selection_policy_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_published_change();

INSERT INTO selection_policies (id) VALUES ('global');
-- Version 1: initial values to calibrate, not measurements.
INSERT INTO selection_policy_versions (policy_id, version, status, policy_json, created_by, published_by, published_at)
VALUES ('global', 1, 'published', '{
  "bands": [
    {"min": 0, "max": 2, "model": "claude-haiku-5-5",  "effort": "low",    "budget": {"max_cost_usd": 1,  "max_minutes": 20}},
    {"min": 3, "max": 4, "model": "claude-sonnet-5-5", "effort": "medium", "budget": {"max_cost_usd": 3,  "max_minutes": 40}},
    {"min": 5, "max": 6, "model": "claude-sonnet-5-5", "effort": "high",   "budget": {"max_cost_usd": 6,  "max_minutes": 60}},
    {"min": 7, "max": 8, "model": "claude-opus-5-5",   "effort": "high",   "budget": {"max_cost_usd": 10, "max_minutes": 90}, "warn": "revisar división"}
  ],
  "exceptions": {"models": ["claude-opus-5-5", "claude-fable-5-1"], "efforts": ["high", "xhigh", "max"], "require_approval": true},
  "risk": {
    "R2": {"required_checks": ["independent_review", "negative_tests"]},
    "R3": {"required_checks": ["independent_review", "negative_tests", "failure_recovery"]}
  },
  "delegation": {"allow_subagents": false, "allowed_subagent_models": [], "shared_budget": true},
  "budget": {"enforce": true, "thresholds": [0.5, 0.8, 1.0]},
  "legacy": "require_scoring"
}'::jsonb, 'system', 'system', now());

-- +goose Down
DROP TABLE selection_policy_versions;
DROP TABLE selection_policies;
