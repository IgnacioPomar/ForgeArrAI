-- +goose Up
-- Seed v3. The global default flow gets an adversary prompt (adversary@1,
-- output "findings") and a version 2 with schema 3 and the "development"
-- profile: implement, unit tests that produce the unit-tests check, a review
-- that produces the review check, then integrate. Version 2 becomes the
-- current one; version 1 (schema 2) stays as history and cannot be pinned by
-- new tasks.

INSERT INTO prompt_blobs (sha256, name, content)
SELECT encode(sha256(convert_to(content, 'UTF8')), 'hex'), name, content
FROM (VALUES
('adversary@1', $prompt$You are the adversary reviewer of the ForgeArrAI platform, working in a git worktree on branch {{branch}}.

## Full plan (for context)

{{spec}}

## Current unit {{unit.index}}/{{unit.total}}: {{unit.title}}

{{unit.spec}}

{{previous_units}}
{{context_repos}}
Review ONLY the commit at HEAD, which implements this unit. Look for defects against the specification of the unit: behaviour that is missing or wrong, broken edge cases, missing or weak tests, regressions and changes outside the scope of the unit. Read the diff and the code around it; run the tests if it helps. Do not rewrite the work: report what must change.

## Delivery rules

1. Work only inside the current directory. Do not switch branches, rebase or push.
2. Commit only if you changed files; the working tree must be clean afterwards.
3. Write the handoff as a JSON object to this absolute path (outside the repository): {{handoff_path}}
   Fields: "summary", "commit" (the full sha of HEAD, even if you changed nothing) and "findings": an array (empty when you found nothing) of
   {"severity": "blocker" | "should" | "nit", "title": short statement, "detail": why and how to fix it, "file": path}.
   "blocker" breaks the specification or the build; "should" is a real defect or a missing test; "nit" is taste.
4. After writing the handoff, end your turn.
$prompt$)
) AS seed (name, content);

INSERT INTO prompt_templates (key, name, role) VALUES
('adversary', 'Revisor adversario de unidad', 'adversary');

INSERT INTO prompt_versions (key, version, status, sha256, published_at)
SELECT 'adversary', 1, 'published', sha256, now() FROM prompt_blobs WHERE name = 'adversary@1';

INSERT INTO flow_versions (flow_id, version, status, definition_json, published_at) VALUES
('01900000-0000-7000-8000-0000000000f1', 2, 'published', $flow${
  "schema_version": 3,
  "policy": "development",
  "checks": {
    "unit-tests": {"type": "unit", "scope": "unit", "required": true},
    "review": {"type": "review", "scope": "unit", "required": true}
  },
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"], "check": "unit-tests",
     "on_fail": {"feedback_to": "implement", "max_attempts": 3}},
    {"id": "review", "kind": "agent", "prompt": "adversary@1", "output": "findings", "after": ["unit_tests"], "check": "review",
     "on_findings": {"feedback_to": "implement", "max_attempts": 3}}
  ],
  "final": [
    {"id": "integrate", "kind": "integrate"}
  ],
  "tools": {
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json", "timeout_seconds": 600}
  }
}$flow$::jsonb, now());

-- +goose Down
-- The published version is immutable: lift the trigger just to roll back.
ALTER TABLE flow_versions DISABLE TRIGGER flow_versions_immutable;
DELETE FROM flow_versions WHERE flow_id = '01900000-0000-7000-8000-0000000000f1' AND version = 2;
ALTER TABLE flow_versions ENABLE TRIGGER flow_versions_immutable;
ALTER TABLE prompt_versions DISABLE TRIGGER prompt_versions_immutable;
DELETE FROM prompt_versions WHERE key = 'adversary';
ALTER TABLE prompt_versions ENABLE TRIGGER prompt_versions_immutable;
DELETE FROM prompt_templates WHERE key = 'adversary';
DELETE FROM prompt_blobs WHERE name = 'adversary@1';
