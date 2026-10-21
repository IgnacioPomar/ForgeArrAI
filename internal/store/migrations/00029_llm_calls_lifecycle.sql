-- +goose Up
-- Lifecycle of the call rows. A call is registered when the work item is leased
-- (status running) and the same row is closed when the result or the failure
-- arrives, so the list of calls can show a call in progress. The run of a
-- running call does not exist yet (it is created with the result), so run_id
-- becomes nullable until the row is closed.
--
-- The new columns say how the call was made: the agent session it used, the
-- call it continues (previous_call_id), whether it resumed the session or fell
-- back to a new one, what prompt it sent (full, delta or none), the prompt and
-- skill it carried (key@version), the source it came from (jsonb
-- {kind, version, sent}) and the call it answers (responds_to_call_id).
-- The migration is additive and nothing is backfilled.

ALTER TABLE llm_calls ALTER COLUMN run_id DROP NOT NULL;

ALTER TABLE llm_calls DROP CONSTRAINT llm_calls_status_check;
ALTER TABLE llm_calls ADD CONSTRAINT llm_calls_status_check
    CHECK (status IN ('running', 'succeeded', 'failed', 'cancelled'));

ALTER TABLE llm_calls
    ADD COLUMN agent_session_id    text NOT NULL DEFAULT '',
    ADD COLUMN previous_call_id    bigint NULL REFERENCES llm_calls (id) ON DELETE SET NULL,
    ADD COLUMN resumed             boolean NOT NULL DEFAULT false,
    ADD COLUMN fallback            boolean NOT NULL DEFAULT false,
    ADD COLUMN prompt_sent         text NOT NULL DEFAULT 'none' CHECK (prompt_sent IN ('full', 'delta', 'none')),
    ADD COLUMN prompt_ref          text NOT NULL DEFAULT '',
    ADD COLUMN skill_ref           text NOT NULL DEFAULT '',
    ADD COLUMN source_ref          jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN responds_to_call_id bigint NULL REFERENCES llm_calls (id) ON DELETE SET NULL;

CREATE INDEX llm_calls_idea_status ON llm_calls (idea_id, status);

-- +goose Down
DROP INDEX llm_calls_idea_status;
ALTER TABLE llm_calls
    DROP COLUMN responds_to_call_id,
    DROP COLUMN source_ref,
    DROP COLUMN skill_ref,
    DROP COLUMN prompt_ref,
    DROP COLUMN prompt_sent,
    DROP COLUMN fallback,
    DROP COLUMN resumed,
    DROP COLUMN previous_call_id,
    DROP COLUMN agent_session_id;
-- The rows still running or without run cannot exist in the old shape.
DELETE FROM llm_calls WHERE status = 'running' OR run_id IS NULL;
ALTER TABLE llm_calls DROP CONSTRAINT llm_calls_status_check;
ALTER TABLE llm_calls ADD CONSTRAINT llm_calls_status_check
    CHECK (status IN ('succeeded', 'failed', 'cancelled'));
ALTER TABLE llm_calls ALTER COLUMN run_id SET NOT NULL;
