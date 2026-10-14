-- +goose Up
-- Risk of the work. A notebook may set a default risk, inherited by its
-- children like the flow; the planner may propose one for a plan, fixed when
-- the plan is approved. Both are validated against the risk levels of the
-- flows (low, medium, high); empty or NULL means unknown.
ALTER TABLE space ADD COLUMN default_risk text CHECK (default_risk IN ('low', 'medium', 'high'));
ALTER TABLE plan_versions ADD COLUMN proposed_risk text NOT NULL DEFAULT ''
    CHECK (proposed_risk IN ('', 'low', 'medium', 'high'));

-- +goose Down
ALTER TABLE plan_versions DROP COLUMN proposed_risk;
ALTER TABLE space DROP COLUMN default_risk;
