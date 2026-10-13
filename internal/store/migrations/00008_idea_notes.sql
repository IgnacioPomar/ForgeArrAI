-- +goose Up
-- Notes the user adds on their own in the questions tab: a question or a
-- change request for the next planner round. Immutable, like answers;
-- used_in_round is the round that first got the note.
CREATE TABLE idea_notes (
    id            bigserial PRIMARY KEY,
    idea_id       text NOT NULL REFERENCES ideas (id),
    round         integer NOT NULL,          -- latest plan round when written
    position      integer NOT NULL DEFAULT 0,
    text          text NOT NULL CHECK (text <> ''),
    request_key   text,                      -- Idempotency-Key of the submission
    used_in_round integer,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idea_notes_idea ON idea_notes (idea_id, id);
CREATE UNIQUE INDEX idea_notes_request ON idea_notes (idea_id, request_key, position) WHERE request_key IS NOT NULL;

-- +goose Down
DROP TABLE idea_notes;
