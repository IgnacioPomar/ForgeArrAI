-- +goose Up
-- Elaboration of a story by conversation with the AI. A story has at most one
-- conversation; its messages and the drafts proposed along it are kept apart
-- from the description of the story (idea_versions), which changes only when
-- a draft is applied. Each turn is a read-only run.

-- The runs of the turns appear in the same transcript as the rest.
ALTER TABLE runs DROP CONSTRAINT runs_kind_check;
ALTER TABLE runs ADD CONSTRAINT runs_kind_check CHECK (kind IN ('plan', 'review', 'implementation', 'elaborate'));

-- The conversation pins the prompt it started with (key, version and hash of
-- the text), so later changes of the notebook do not alter it. override_sha256
-- is a text that replaces the pinned one for this story only.
CREATE TABLE idea_chats (
    id              uuid PRIMARY KEY,
    idea_id         text NOT NULL UNIQUE REFERENCES ideas (id) ON DELETE CASCADE,
    tool            text NOT NULL CHECK (tool IN ('claude', 'codex')),
    model           text NOT NULL,
    prompt_key      text NOT NULL,
    prompt_version  integer NOT NULL CHECK (prompt_version > 0),
    prompt_sha256   text NOT NULL REFERENCES prompt_blobs (sha256),
    override_sha256 text REFERENCES prompt_blobs (sha256),
    session_id      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE idea_chat_messages (
    id              uuid PRIMARY KEY,
    chat_id         uuid NOT NULL REFERENCES idea_chats (id) ON DELETE CASCADE,
    seq             integer NOT NULL CHECK (seq > 0),
    role            text NOT NULL CHECK (role IN ('user', 'assistant', 'system')),
    content_md      text NOT NULL DEFAULT '',
    run_id          text REFERENCES runs (id),
    status          text NOT NULL CHECK (status IN ('pending', 'running', 'done', 'failed', 'cancelled')),
    tool            text NOT NULL DEFAULT '',
    model_requested text NOT NULL DEFAULT '',
    model_used      text NOT NULL DEFAULT '',
    output_json     jsonb,
    error           text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (chat_id, seq)
);
CREATE INDEX idea_chat_messages_run ON idea_chat_messages (run_id) WHERE run_id IS NOT NULL;
-- At most one turn in flight per conversation.
CREATE UNIQUE INDEX idea_chat_messages_active ON idea_chat_messages (chat_id)
    WHERE role = 'assistant' AND status IN ('pending', 'running');

-- Drafts of the story: rows are only appended. applied_version is the version
-- of the story that came out of applying the draft.
CREATE TABLE idea_chat_drafts (
    id              uuid PRIMARY KEY,
    chat_id         uuid NOT NULL REFERENCES idea_chats (id) ON DELETE CASCADE,
    message_id      uuid REFERENCES idea_chat_messages (id) ON DELETE SET NULL,
    content_md      text NOT NULL,
    source          text NOT NULL CHECK (source IN ('ai', 'user')),
    applied_version integer,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idea_chat_drafts_chat ON idea_chat_drafts (chat_id, created_at);

-- A notebook chooses the elaboration prompt of its stories; children inherit.
ALTER TABLE space ADD COLUMN elaboration_prompt_key text REFERENCES prompt_templates (key) ON DELETE SET NULL;

-- Seed: the base prompt and the output schema. The hash of each blob is
-- computed from its content, so the stored text and its address agree.
INSERT INTO prompt_blobs (sha256, name, content)
SELECT encode(sha256(convert_to(content, 'UTF8')), 'hex'), name, content
FROM (VALUES
('idea-elaboration@1', $prompt$You are the story elaboration assistant of the ForgeArrAI platform. You help the user turn a rough sketch into a clear, verified story by conversing with them. You do not plan and you do not implement: you only read, check and write.

## How to work

- Read the current story and the conversation so far. Answer the last user message in `reply_md`, in the language of the story.
- When a repository is available, check the claims of the story against the code and the documentation before affirming them: read the files, do not guess. Never modify files.
- When no repository is available, or you cannot read it, say so: set `verification.status` to `not_possible` and explain why in `verification.note`. Never present an unchecked claim as verified.
- Cite what you relied on in `references`: `kind` is `code`, `doc` or `other`; `path` is relative to the repository; `lines` is a range such as `120-148` (empty if it does not apply); `note` says what it proves.
- Set `verification.status` to `verified` when every claim you made was checked, `partial` when only some were, and `not_possible` when none could be.
- Classify what you found in `classification`: `confirmed` are facts you verified, `suggestions` are proposals the user may accept or reject, and `open_questions` are decisions only the user can take. Ask few, concrete questions.
- Do not invent requirements. Keep what the user decided and mark anything you add as a suggestion.

## The draft

`draft_md` is the full text of the story as it would read once the conversation is applied: Markdown, self-contained, with context, goal, decisions, scope and what is out of scope. Write it only when the user asks for the wording or when the story is clear enough to propose it; otherwise set it to `null`. When you write it, send the whole text, never a patch, and do not repeat it in `reply_md`.

## Output

Answer only with the JSON object required by the output schema.$prompt$),
('elaboration_output.schema.json', $schema${
  "type": "object",
  "additionalProperties": false,
  "required": ["reply_md", "references", "verification", "classification", "draft_md"],
  "properties": {
    "reply_md": {"type": "string"},
    "references": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["kind", "path", "lines", "note"],
        "properties": {
          "kind": {"type": "string", "enum": ["code", "doc", "other"]},
          "path": {"type": "string"},
          "lines": {"type": "string"},
          "note": {"type": "string"}
        }
      }
    },
    "verification": {
      "type": "object",
      "additionalProperties": false,
      "required": ["status", "note"],
      "properties": {
        "status": {"type": "string", "enum": ["verified", "partial", "not_possible"]},
        "note": {"type": "string"}
      }
    },
    "classification": {
      "type": "object",
      "additionalProperties": false,
      "required": ["confirmed", "suggestions", "open_questions"],
      "properties": {
        "confirmed": {"type": "array", "items": {"type": "string"}},
        "suggestions": {"type": "array", "items": {"type": "string"}},
        "open_questions": {"type": "array", "items": {"type": "string"}}
      }
    },
    "draft_md": {"type": ["string", "null"]}
  }
}$schema$)
) AS seed (name, content);

INSERT INTO prompt_templates (key, name, role) VALUES
('idea-elaboration', 'Elaboración de historias', 'elaborator');

INSERT INTO prompt_versions (key, version, status, sha256, schema_sha256, published_at)
SELECT 'idea-elaboration', 1, 'published', p.sha256, s.sha256, now()
FROM prompt_blobs p, prompt_blobs s
WHERE p.name = 'idea-elaboration@1' AND s.name = 'elaboration_output.schema.json';

-- +goose Down
ALTER TABLE prompt_versions DISABLE TRIGGER prompt_versions_immutable;
DELETE FROM prompt_versions WHERE key = 'idea-elaboration';
ALTER TABLE prompt_versions ENABLE TRIGGER prompt_versions_immutable;
DELETE FROM prompt_templates WHERE key = 'idea-elaboration';
ALTER TABLE space DROP COLUMN elaboration_prompt_key;
DROP TABLE idea_chat_drafts;
DROP TABLE idea_chat_messages;
DROP TABLE idea_chats;
DELETE FROM prompt_blobs WHERE name IN ('idea-elaboration@1', 'elaboration_output.schema.json');
DELETE FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE kind = 'elaborate');
DELETE FROM runs WHERE kind = 'elaborate';
ALTER TABLE runs DROP CONSTRAINT runs_kind_check;
ALTER TABLE runs ADD CONSTRAINT runs_kind_check CHECK (kind IN ('plan', 'review', 'implementation'));
