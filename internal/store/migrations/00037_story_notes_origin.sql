-- +goose Up
-- A note of a story is written by the user or by the platform: the one of the
-- planner round that follows an accepted redesign. Only those of the user are
-- part of the instructions of the agents.
ALTER TABLE story_notes ADD COLUMN origin text NOT NULL DEFAULT 'user'
    CONSTRAINT story_notes_origin_check CHECK (origin IN ('user', 'platform'));
-- The redesign notes written before: alone in their round, without a request
-- key and with the fixed opening of the platform.
UPDATE story_notes SET origin = 'platform'
WHERE request_key IS NULL AND position = 0
  AND text LIKE 'The implementing agent requested a redesign%';

-- +goose Down
ALTER TABLE story_notes DROP COLUMN origin;
