-- name: InsertWorkItem :exec
INSERT INTO work_items (id, phase_step_id, kind, status, runner_id, lease_expires_at, available_at,
    input_git_commit, attempt_count, max_attempts, output_schema, affinity_runner_id, capability,
    cancel_requested, payload)
VALUES (@id, @phase_step_id, @kind, @status, @runner_id, @lease_expires_at, @available_at,
    @input_git_commit, @attempt_count, @max_attempts, @output_schema, @affinity_runner_id, @capability,
    @cancel_requested, @payload);

-- name: FailExhaustedLeases :exec
-- Items whose lease expired with no attempts left fail instead of being leased again.
UPDATE work_items SET status = 'FAILED', runner_id = ''
WHERE status = 'LEASED' AND lease_expires_at <= @now::timestamptz AND max_attempts > 0 AND attempt_count >= max_attempts;

-- name: ClaimNextWorkItem :one
WITH next AS (
    SELECT w.id FROM work_items w
    WHERE ((w.status = 'READY' AND w.available_at <= @now::timestamptz) OR (w.status = 'LEASED' AND w.lease_expires_at <= @now::timestamptz))
      AND (w.affinity_runner_id = '' OR w.affinity_runner_id = @runner_id)
      AND (w.capability = '' OR @any_capability::boolean OR string_to_array(w.capability, ',') <@ @capabilities::text[])
    ORDER BY w.available_at, w.seq
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE work_items SET status = 'LEASED', runner_id = @runner_id, lease_expires_at = @lease_until::timestamptz,
    attempt_count = attempt_count + 1
FROM next WHERE work_items.id = next.id
RETURNING work_items.*;

-- name: GetWorkItem :one
SELECT * FROM work_items WHERE id = @id;

-- name: GetWorkItemForUpdate :one
SELECT * FROM work_items WHERE id = @id FOR UPDATE;

-- name: UpdateWorkItem :exec
UPDATE work_items SET status = @status, runner_id = @runner_id, lease_expires_at = @lease_expires_at,
    available_at = @available_at, input_git_commit = @input_git_commit, attempt_count = @attempt_count,
    max_attempts = @max_attempts, output_schema = @output_schema, affinity_runner_id = @affinity_runner_id,
    capability = @capability, cancel_requested = @cancel_requested, payload = @payload
WHERE id = @id;

-- name: GetWorkResult :one
SELECT * FROM work_results WHERE work_item_id = @work_item_id AND idempotency_key = @idempotency_key;

-- name: InsertWorkResult :one
INSERT INTO work_results (work_item_id, idempotency_key, result_version, output)
VALUES (@work_item_id, @idempotency_key,
    (SELECT COALESCE(MAX(result_version), 0) + 1 FROM work_results r WHERE r.work_item_id = @work_item_id),
    @output)
RETURNING result_version;

-- name: LatestWorkResult :one
SELECT * FROM work_results WHERE work_item_id = @work_item_id ORDER BY result_version DESC LIMIT 1;

-- name: UpsertRunner :exec
INSERT INTO runners (id, capabilities, agents, last_seen_at) VALUES (@id, @capabilities, @agents, @last_seen_at)
ON CONFLICT (id) DO UPDATE SET capabilities = EXCLUDED.capabilities, agents = EXCLUDED.agents, last_seen_at = EXCLUDED.last_seen_at;

-- name: ListRunners :many
SELECT * FROM runners ORDER BY last_seen_at DESC;
