-- +goose Up
-- Flows (the circuit of each task is read from a published version) and
-- prompts (versioned templates over content-addressed blobs). Published
-- versions are immutable; drafts can still change until they are published.

-- Prompt templates. Each version points to the blob that holds its text, so
-- a run keeps the hash of exactly what the agent received.
CREATE TABLE prompt_templates (
    key        text PRIMARY KEY CHECK (key ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    role       text NOT NULL CHECK (btrim(role) <> ''),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE prompt_versions (
    key           text NOT NULL REFERENCES prompt_templates (key) ON DELETE RESTRICT,
    version       integer NOT NULL CHECK (version > 0),
    status        text NOT NULL CHECK (status IN ('draft', 'published')),
    sha256        text NOT NULL REFERENCES prompt_blobs (sha256),
    schema_sha256 text REFERENCES prompt_blobs (sha256),
    created_at    timestamptz NOT NULL DEFAULT now(),
    published_at  timestamptz,
    CHECK ((status = 'published') = (published_at IS NOT NULL)),
    PRIMARY KEY (key, version)
);
-- At most one draft per template; the next version is created when it is
-- published.
CREATE UNIQUE INDEX prompt_versions_draft ON prompt_versions (key) WHERE status = 'draft';

-- Flows: the head of a flow (name and scope) and its versions. space_id NULL
-- is a global flow; global_default marks the flow used when no notebook or
-- idea chooses another one.
CREATE TABLE flows (
    id             uuid PRIMARY KEY,
    space_id       uuid REFERENCES space (id) ON DELETE RESTRICT,
    name           text NOT NULL CHECK (btrim(name) <> ''),
    global_default boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT global_default OR space_id IS NULL)
);
CREATE UNIQUE INDEX flows_name ON flows (space_id, lower(name)) NULLS NOT DISTINCT;
CREATE UNIQUE INDEX flows_global_default ON flows (global_default) WHERE global_default;

CREATE TABLE flow_versions (
    flow_id         uuid NOT NULL REFERENCES flows (id) ON DELETE CASCADE,
    version         integer NOT NULL CHECK (version > 0),
    status          text NOT NULL CHECK (status IN ('draft', 'published')),
    definition_json jsonb NOT NULL,
    -- Node positions of the graphical editor. They are not part of the
    -- definition: the runner never reads them.
    layout_json     jsonb,
    created_at      timestamptz NOT NULL DEFAULT now(),
    published_at    timestamptz,
    CHECK ((status = 'published') = (published_at IS NOT NULL)),
    PRIMARY KEY (flow_id, version)
);
CREATE UNIQUE INDEX flow_versions_draft ON flow_versions (flow_id) WHERE status = 'draft';

-- Published versions and prompts never change, and cannot be deleted while
-- anything refers to them through the versions.
-- +goose StatementBegin
CREATE FUNCTION forbid_published_change() RETURNS trigger AS $$
BEGIN
    IF OLD.status = 'published' THEN
        RAISE EXCEPTION '% of a published % is immutable', TG_OP, TG_TABLE_NAME
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER prompt_versions_immutable BEFORE UPDATE OR DELETE ON prompt_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_published_change();
CREATE TRIGGER flow_versions_immutable BEFORE UPDATE OR DELETE ON flow_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_published_change();

-- A notebook chooses the flow for its children, an idea can override it.
ALTER TABLE space ADD COLUMN default_flow_id uuid REFERENCES flows (id) ON DELETE SET NULL;
ALTER TABLE ideas ADD COLUMN flow_id uuid REFERENCES flows (id) ON DELETE SET NULL;
CREATE INDEX ideas_flow ON ideas (flow_id) WHERE flow_id IS NOT NULL;


-- Seed. The prompts are the v1 templates of the runner: the implementation
-- of a unit and the correction in the same session, with the rules of the
-- handoff. The hash of each blob is computed from its content, so the
-- stored text and its address always agree.
INSERT INTO prompt_blobs (sha256, name, content)
SELECT encode(sha256(convert_to(content, 'UTF8')), 'hex'), name, content
FROM (VALUES
('implementer@1', $prompt$You are the implementer agent of the ForgeArrAI platform, working in a git worktree on branch {{branch}}.

## Full plan (for context)

{{spec}}

## Current unit {{unit.index}}/{{unit.total}}: {{unit.title}}

{{unit.spec}}

{{previous_units}}
{{context_repos}}
Implement ONLY this unit: do not start later units of the plan. Leave the tree building and the tests green. Deliver it as one commit (the platform squashes several commits of the unit into one); never merge.

## Delivery rules

1. Work only inside the current directory. Do not switch branches, rebase or push.
2. When you are done, commit all your changes on the current branch with git. The working tree must be clean afterwards (no uncommitted or untracked files).
3. Then write the handoff as a JSON object to this absolute path (outside the repository): {{handoff_path}}
   Fields: "summary" (what you did), "commit" (the full sha of HEAD after your commit), "files_changed" (array of paths), "notes" (risks, open points),
   "report_md" (the implementation report in Markdown, written for the person who reviews the delivery, in the language of the specification, with exactly these sections:
   "## Resumen", "## Cambios" (files and components), "## Decisiones y desviaciones respecto al plan", "## Verificación" (tests and commands you ran, with their result)
   and "## Pendientes y riesgos"; the platform adds the links to the branch and the run).
   The same path is in the environment variable FORGE_HANDOFF_PATH.
4. After writing the handoff, end your turn. Do not wait for the tests: the platform runs them on your commit (command: {{test_command}}) and will come back to you in this same session if they fail.
$prompt$),
('implementer-fix@1', $prompt$The platform ran the tests on your delivered commit {{tested_commit}} and they FAILED. This is correction round {{round}} of {{max_corrections}}.

## Test diagnostic

```
{{diagnostics}}
```

{{previous_handoff}}
Fix the cause of the failure without weakening or deleting the tests, unless the specification requires it.

You are still on unit {{unit.index}}/{{unit.total}} ({{unit.title}}): fix it without starting later units.

## Delivery rules

1. Work only inside the current directory. Do not switch branches, rebase or push.
2. When you are done, commit all your changes on the current branch with git. The working tree must be clean afterwards (no uncommitted or untracked files).
3. Then write the handoff as a JSON object to this absolute path (outside the repository): {{handoff_path}}
   Fields: "summary" (what you did), "commit" (the full sha of HEAD after your commit), "files_changed" (array of paths), "notes" (risks, open points),
   "report_md" (the implementation report in Markdown, written for the person who reviews the delivery, in the language of the specification, with exactly these sections:
   "## Resumen", "## Cambios" (files and components), "## Decisiones y desviaciones respecto al plan", "## Verificación" (tests and commands you ran, with their result)
   and "## Pendientes y riesgos"; the platform adds the links to the branch and the run).
   The same path is in the environment variable FORGE_HANDOFF_PATH.
4. After writing the handoff, end your turn. Do not wait for the tests: the platform runs them on your commit (command: {{test_command}}) and will come back to you in this same session if they fail.
$prompt$)
) AS seed (name, content);

INSERT INTO prompt_templates (key, name, role) VALUES
('implementer', 'Implementador de unidad', 'implementer'),
('implementer-fix', 'Corrección del implementador', 'implementer');

INSERT INTO prompt_versions (key, version, status, sha256, published_at)
SELECT 'implementer', 1, 'published', sha256, now() FROM prompt_blobs WHERE name = 'implementer@1';
INSERT INTO prompt_versions (key, version, status, sha256, published_at)
SELECT 'implementer-fix', 1, 'published', sha256, now() FROM prompt_blobs WHERE name = 'implementer-fix@1';

-- The global default flow: implement, unit tests with corrections in the
-- same session, then integrate. Its tests run the Go suite of the repository.
INSERT INTO flows (id, space_id, name, global_default)
VALUES ('01900000-0000-7000-8000-0000000000f1', NULL, 'Por defecto', true);
INSERT INTO flow_versions (flow_id, version, status, definition_json, published_at) VALUES
('01900000-0000-7000-8000-0000000000f1', 1, 'published', $flow${
  "schema_version": 2,
  "unit": [
    {"id": "implement", "kind": "agent", "prompt": "implementer@1", "session": "unit"},
    {"id": "unit_tests", "kind": "tool", "tool": "unit-tests", "after": ["implement"],
     "on_fail": {"feedback_to": "implement", "max_attempts": 3}}
  ],
  "final": [
    {"id": "integrate", "kind": "integrate"}
  ],
  "tools": {
    "unit-tests": {"command": "go test -json ./...", "evaluator": "go-test-json", "timeout_seconds": 600}
  }
}$flow$::jsonb, now());

-- +goose Down
DROP INDEX ideas_flow;
ALTER TABLE ideas DROP COLUMN flow_id;
ALTER TABLE space DROP COLUMN default_flow_id;
DROP TRIGGER flow_versions_immutable ON flow_versions;
DROP TRIGGER prompt_versions_immutable ON prompt_versions;
DROP FUNCTION forbid_published_change();
DROP TABLE flow_versions;
DROP TABLE flows;
DROP TABLE prompt_versions;
DROP TABLE prompt_templates;
DELETE FROM prompt_blobs WHERE name IN ('implementer@1', 'implementer-fix@1');
