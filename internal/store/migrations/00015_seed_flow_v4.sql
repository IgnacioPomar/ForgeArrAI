-- +goose Up
-- Seed v4. The global default flow gets a version 3 with schema 4 for the
-- branch-per-idea lifecycle: implement, unit tests that produce the
-- unit-tests check and a review that produces the review check, then the
-- unit is published into the idea branch (publish_unit) and the final stage
-- finalizes the idea (finalize_idea). It no longer integrates: integrating
-- into the target branch is an explicit operation. Its gates are the
-- defaults written out: publishing a unit runs the unit checks again
-- (urgency may skip them), finalizing runs no final check (the profile
-- demands none) and the integration runs every required check; all of
-- them reuse the evidence of an identical tree. Version 3 becomes the
-- current one; versions 1 and 2 stay as history.

INSERT INTO flow_versions (flow_id, version, status, definition_json, published_at) VALUES
('01900000-0000-7000-8000-0000000000f1', 3, 'published', $flow${
  "schema_version": 4,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "gates": {
    "publish_unit": {"check_types": ["unit"], "skip_if_tree_tested": true, "allow_urgent_skip": true},
    "finalize_idea": {"check_types": [], "skip_if_tree_tested": true},
    "integration": {"check_types": ["unit", "review"], "skip_if_tree_tested": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 3}},
    {"id": "review", "kind": "agent", "prompt": "adversary@1", "output": "findings", "after": ["unit_tests"], "check": "review",
     "on_findings": {"feedback_to": "implement", "max_attempts": 3}},
    {"id": "publish", "kind": "publish_unit", "after": ["review"]}
  ],
  "final": [
    {"id": "finalize", "kind": "finalize_idea"}
  ],
  "tools": {
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json", "timeout_seconds": 600}
  }
}$flow$::jsonb, now());

-- +goose Down
-- The published version is immutable: lift the trigger just to roll back.
ALTER TABLE flow_versions DISABLE TRIGGER flow_versions_immutable;
DELETE FROM flow_versions WHERE flow_id = '01900000-0000-7000-8000-0000000000f1' AND version = 3;
ALTER TABLE flow_versions ENABLE TRIGGER flow_versions_immutable;
