-- Conversations of elaboration of a story, their messages and drafts.

-- name: InsertIdeaChat :exec
INSERT INTO idea_chats (id, idea_id, tool, model, prompt_key, prompt_version, prompt_sha256, override_sha256, session_id, created_at, updated_at)
VALUES (@id, @idea_id, @tool, @model, @prompt_key, @prompt_version, @prompt_sha256, sqlc.narg(override_sha256), '', @now, @now);

-- name: GetIdeaChatByIdea :one
SELECT * FROM idea_chats WHERE idea_id = @idea_id;

-- name: GetIdeaChatForUpdate :one
SELECT * FROM idea_chats WHERE idea_id = @idea_id FOR UPDATE;

-- name: SetIdeaChatModel :exec
UPDATE idea_chats SET tool = @tool, model = @model, session_id = @session_id, updated_at = @updated_at WHERE id = @id;

-- name: SetIdeaChatSession :exec
UPDATE idea_chats SET session_id = @session_id, updated_at = @updated_at WHERE id = @id;

-- name: SetIdeaChatPrompt :exec
UPDATE idea_chats SET prompt_version = @prompt_version, prompt_sha256 = @prompt_sha256, updated_at = @updated_at WHERE id = @id;

-- name: SetIdeaChatOverride :exec
UPDATE idea_chats SET override_sha256 = sqlc.narg(override_sha256), updated_at = @updated_at WHERE id = @id;

-- name: NextChatMessageSeq :one
SELECT (COALESCE(max(seq), 0) + 1)::int AS seq FROM idea_chat_messages WHERE chat_id = @chat_id;

-- name: InsertChatMessage :exec
INSERT INTO idea_chat_messages (id, chat_id, seq, role, content_md, run_id, status, tool, model_requested, model_used, output_json, error, created_at)
VALUES (@id, @chat_id, @seq, @role, @content_md, sqlc.narg(run_id), @status, @tool, @model_requested, @model_used, sqlc.narg(output_json), @error, @created_at);

-- name: GetChatMessage :one
SELECT * FROM idea_chat_messages WHERE id = @id AND chat_id = @chat_id;

-- name: GetChatMessageByRun :one
SELECT * FROM idea_chat_messages WHERE run_id = @run_id;

-- name: ListChatMessages :many
SELECT * FROM idea_chat_messages WHERE chat_id = @chat_id ORDER BY seq;

-- name: GetActiveChatTurn :one
SELECT * FROM idea_chat_messages WHERE chat_id = @chat_id AND role = 'assistant' AND status IN ('pending', 'running');

-- HasActiveChatTurn tells whether the story has a turn in flight; plan and
-- review rounds share the checkout and refuse to start meanwhile.
-- name: HasActiveChatTurn :one
SELECT EXISTS (
    SELECT 1 FROM idea_chat_messages m JOIN idea_chats c ON c.id = m.chat_id
    WHERE c.idea_id = @idea_id AND m.role = 'assistant' AND m.status IN ('pending', 'running')
)::bool AS active;

-- name: SetChatMessageRun :exec
UPDATE idea_chat_messages SET run_id = @run_id, status = @status WHERE id = @id;

-- name: SetChatMessageStatus :exec
UPDATE idea_chat_messages SET status = @status, error = @error WHERE id = @id;

-- name: CompleteChatMessage :exec
UPDATE idea_chat_messages SET status = 'done', content_md = @content_md, model_used = @model_used,
    output_json = sqlc.narg(output_json), error = ''
WHERE id = @id;

-- name: InsertChatDraft :exec
INSERT INTO idea_chat_drafts (id, chat_id, message_id, content_md, source, created_at)
VALUES (@id, @chat_id, sqlc.narg(message_id), @content_md, @source, @created_at);

-- name: GetChatDraft :one
SELECT * FROM idea_chat_drafts WHERE id = @id AND chat_id = @chat_id;

-- name: GetLatestChatDraft :one
SELECT * FROM idea_chat_drafts WHERE chat_id = @chat_id ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: ListChatDrafts :many
SELECT * FROM idea_chat_drafts WHERE chat_id = @chat_id ORDER BY created_at, id;

-- name: MarkChatDraftApplied :exec
UPDATE idea_chat_drafts SET applied_version = @applied_version WHERE id = @id;

-- The conversation goes before the runs of the idea: its messages point at them.
-- name: DeleteIdeaChatByIdea :exec
DELETE FROM idea_chats WHERE idea_id = @idea_id;

-- name: StartChatMessageByRun :exec
UPDATE idea_chat_messages SET status = 'running' WHERE run_id = @run_id AND status = 'pending';

-- name: RequeueChatMessageByRun :exec
UPDATE idea_chat_messages SET status = 'pending' WHERE run_id = @run_id AND status = 'running';
