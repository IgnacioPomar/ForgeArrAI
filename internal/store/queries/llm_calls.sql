-- name: InsertLLMCall :exec
-- The write is an upsert by lease. A resend overwrites the fields it carries
-- and keeps the stored value where it carries NULL or the empty default: a
-- nullable field, an empty text field (execution, step, task, operation, provider,
-- model, error kind, estimate method), an empty models_used or an empty
-- input_refs. So a complete result written after an incomplete one is not lost.
-- The start keeps the earliest of the two writes (LEAST), so a later resend
-- cannot move it forward.
INSERT INTO llm_calls (story_id, execution_id, run_id, step_attempt_id, work_item_id, lease_attempt, phase, role,
    step_id, task_id, operation_id, round, provider, model, models_used, status, error_kind, cost_usd,
    num_turns, duration_ms, started_at, ended_at, created_at, usage, model_usage, input_tokens, output_tokens,
    cache_read_tokens, cache_creation_tokens, est_input_tokens, est_output_tokens, est_method, prompt_sha256,
    input_refs, findings_count, agent_session_id, previous_call_id, resumed, fallback, prompt_sent, prompt_ref,
    skill_ref, source_ref, responds_to_call_id)
VALUES (@story_id, @execution_id, @run_id, @step_attempt_id, @work_item_id, @lease_attempt, @phase, @role,
    @step_id, @task_id, @operation_id, @round, @provider, @model, COALESCE(@models_used::text[], '{}'),
    @status, @error_kind, @cost_usd, @num_turns, @duration_ms, @started_at, @ended_at, @created_at, @usage,
    @model_usage, @input_tokens, @output_tokens, @cache_read_tokens, @cache_creation_tokens, @est_input_tokens,
    @est_output_tokens, @est_method, @prompt_sha256, COALESCE(@input_refs::jsonb, '{}'), @findings_count,
    @agent_session_id, @previous_call_id, @resumed, @fallback, COALESCE(NULLIF(@prompt_sent::text, ''), 'none'), @prompt_ref, @skill_ref,
    COALESCE(@source_ref::jsonb, '{}'), @responds_to_call_id)
ON CONFLICT (work_item_id, lease_attempt) DO UPDATE SET
    story_id = COALESCE(EXCLUDED.story_id, llm_calls.story_id),
    execution_id = COALESCE(NULLIF(EXCLUDED.execution_id, ''), llm_calls.execution_id),
    run_id = EXCLUDED.run_id,
    step_attempt_id = COALESCE(EXCLUDED.step_attempt_id, llm_calls.step_attempt_id),
    phase = EXCLUDED.phase,
    role = EXCLUDED.role,
    step_id = COALESCE(NULLIF(EXCLUDED.step_id, ''), llm_calls.step_id),
    task_id = COALESCE(NULLIF(EXCLUDED.task_id, ''), llm_calls.task_id),
    operation_id = COALESCE(NULLIF(EXCLUDED.operation_id, ''), llm_calls.operation_id),
    round = COALESCE(EXCLUDED.round, llm_calls.round),
    provider = COALESCE(NULLIF(EXCLUDED.provider, ''), llm_calls.provider),
    model = COALESCE(NULLIF(EXCLUDED.model, ''), llm_calls.model),
    models_used = CASE WHEN cardinality(EXCLUDED.models_used) = 0 THEN llm_calls.models_used ELSE EXCLUDED.models_used END,
    status = EXCLUDED.status,
    error_kind = COALESCE(NULLIF(EXCLUDED.error_kind, ''), llm_calls.error_kind),
    cost_usd = COALESCE(EXCLUDED.cost_usd, llm_calls.cost_usd),
    num_turns = COALESCE(EXCLUDED.num_turns, llm_calls.num_turns),
    duration_ms = COALESCE(EXCLUDED.duration_ms, llm_calls.duration_ms),
    started_at = LEAST(llm_calls.started_at, EXCLUDED.started_at),
    ended_at = COALESCE(EXCLUDED.ended_at, llm_calls.ended_at),
    usage = COALESCE(EXCLUDED.usage, llm_calls.usage),
    model_usage = COALESCE(EXCLUDED.model_usage, llm_calls.model_usage),
    input_tokens = COALESCE(EXCLUDED.input_tokens, llm_calls.input_tokens),
    output_tokens = COALESCE(EXCLUDED.output_tokens, llm_calls.output_tokens),
    cache_read_tokens = COALESCE(EXCLUDED.cache_read_tokens, llm_calls.cache_read_tokens),
    cache_creation_tokens = COALESCE(EXCLUDED.cache_creation_tokens, llm_calls.cache_creation_tokens),
    est_input_tokens = COALESCE(EXCLUDED.est_input_tokens, llm_calls.est_input_tokens),
    est_output_tokens = COALESCE(EXCLUDED.est_output_tokens, llm_calls.est_output_tokens),
    est_method = COALESCE(NULLIF(EXCLUDED.est_method, ''), llm_calls.est_method),
    prompt_sha256 = COALESCE(EXCLUDED.prompt_sha256, llm_calls.prompt_sha256),
    input_refs = CASE WHEN EXCLUDED.input_refs = '{}'::jsonb THEN llm_calls.input_refs ELSE EXCLUDED.input_refs END,
    findings_count = COALESCE(EXCLUDED.findings_count, llm_calls.findings_count),
    agent_session_id = COALESCE(NULLIF(EXCLUDED.agent_session_id, ''), llm_calls.agent_session_id),
    previous_call_id = CASE WHEN @clear_previous::boolean THEN NULL ELSE COALESCE(EXCLUDED.previous_call_id, llm_calls.previous_call_id) END,
    resumed = EXCLUDED.resumed OR llm_calls.resumed,
    fallback = EXCLUDED.fallback OR llm_calls.fallback,
    prompt_sent = CASE WHEN EXCLUDED.prompt_sent = 'none' THEN llm_calls.prompt_sent ELSE EXCLUDED.prompt_sent END,
    prompt_ref = COALESCE(NULLIF(EXCLUDED.prompt_ref, ''), llm_calls.prompt_ref),
    skill_ref = COALESCE(NULLIF(EXCLUDED.skill_ref, ''), llm_calls.skill_ref),
    source_ref = CASE WHEN EXCLUDED.source_ref = '{}'::jsonb THEN llm_calls.source_ref ELSE EXCLUDED.source_ref END,
    responds_to_call_id = COALESCE(EXCLUDED.responds_to_call_id, llm_calls.responds_to_call_id);


-- name: InsertRunningLLMCall :one
-- Registers the call when the work item is leased, before it has a run. It is
-- idempotent by lease: a second lease write keeps the row and only fills what
-- was empty, and never reopens a call that is already closed. Returns the id
-- of the call, so the next call can point to it. The step of an execution already
-- has its run and attempt at the lease, and its row carries them from the
-- start (so the transcript of the call can be read while it runs).
INSERT INTO llm_calls (story_id, execution_id, run_id, step_attempt_id, work_item_id, lease_attempt, phase, role, step_id, task_id,
    operation_id, round, provider, model, status, started_at, created_at, agent_session_id, previous_call_id,
    prompt_ref, skill_ref, source_ref, responds_to_call_id)
VALUES (@story_id, @execution_id, @run_id, @step_attempt_id, @work_item_id, @lease_attempt, @phase, @role, @step_id, @task_id,
    @operation_id, @round, @provider, @model, 'running', @started_at, @created_at, @agent_session_id,
    @previous_call_id, @prompt_ref, @skill_ref, COALESCE(@source_ref::jsonb, '{}'), @responds_to_call_id)
ON CONFLICT (work_item_id, lease_attempt) DO UPDATE SET
    story_id = COALESCE(llm_calls.story_id, EXCLUDED.story_id),
    run_id = COALESCE(llm_calls.run_id, EXCLUDED.run_id),
    step_attempt_id = COALESCE(llm_calls.step_attempt_id, EXCLUDED.step_attempt_id),
    provider = COALESCE(NULLIF(llm_calls.provider, ''), EXCLUDED.provider),
    model = COALESCE(NULLIF(llm_calls.model, ''), EXCLUDED.model),
    agent_session_id = COALESCE(NULLIF(llm_calls.agent_session_id, ''), EXCLUDED.agent_session_id),
    previous_call_id = COALESCE(llm_calls.previous_call_id, EXCLUDED.previous_call_id),
    prompt_ref = COALESCE(NULLIF(llm_calls.prompt_ref, ''), EXCLUDED.prompt_ref),
    skill_ref = COALESCE(NULLIF(llm_calls.skill_ref, ''), EXCLUDED.skill_ref),
    source_ref = CASE WHEN llm_calls.source_ref = '{}'::jsonb THEN EXCLUDED.source_ref ELSE llm_calls.source_ref END,
    responds_to_call_id = COALESCE(llm_calls.responds_to_call_id, EXCLUDED.responds_to_call_id)
RETURNING id;

-- name: CloseRunningLLMCalls :execrows
-- Closes the calls of a work item that are still running and belong to an
-- attempt before below_attempt (lease expired, work cancelled or requeued).
-- Pass a very large below_attempt to close all of them. The status is failed
-- (error_kind lease_lost) or cancelled, as the caller says.
UPDATE llm_calls SET status = @status, error_kind = @error_kind, ended_at = sqlc.arg(ended_at)::timestamptz,
    duration_ms = COALESCE(duration_ms, (EXTRACT(EPOCH FROM (sqlc.arg(ended_at)::timestamptz - started_at)) * 1000)::bigint)
WHERE work_item_id = @work_item_id AND lease_attempt < @below_attempt AND status = 'running';

-- name: ListLLMCallsByStory :many
SELECT * FROM llm_calls WHERE story_id = @story_id ORDER BY started_at, id;

-- name: ListLLMCallsByExecution :many
SELECT * FROM llm_calls WHERE execution_id = @execution_id ORDER BY started_at, id;

-- name: ListLLMCallsByRun :many
SELECT * FROM llm_calls WHERE run_id = @run_id ORDER BY started_at, id;

-- name: ListLLMCallsByStepAttempt :many
SELECT * FROM llm_calls WHERE step_attempt_id = @step_attempt_id ORDER BY started_at, id;

-- name: SumLLMCallsByStory :one
-- The combined tokens use the value of the CLI when it exists and the estimate
-- otherwise. estimated_calls counts the calls where either token column falls
-- back to the estimate.
SELECT count(*)::bigint AS calls,
    count(*) FILTER (WHERE (input_tokens IS NULL OR output_tokens IS NULL) AND est_method <> '')::bigint AS estimated_calls,
    COALESCE(sum(cost_usd), 0)::double precision AS cost_usd,
    COALESCE(sum(input_tokens), 0)::bigint AS input_tokens,
    COALESCE(sum(output_tokens), 0)::bigint AS output_tokens,
    COALESCE(sum(cache_read_tokens), 0)::bigint AS cache_read_tokens,
    COALESCE(sum(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
    COALESCE(sum(est_input_tokens), 0)::bigint AS est_input_tokens,
    COALESCE(sum(est_output_tokens), 0)::bigint AS est_output_tokens,
    COALESCE(sum(COALESCE(input_tokens, est_input_tokens)), 0)::bigint AS combined_input_tokens,
    COALESCE(sum(COALESCE(output_tokens, est_output_tokens)), 0)::bigint AS combined_output_tokens,
    COALESCE(sum(duration_ms), 0)::bigint AS duration_ms
FROM llm_calls WHERE story_id = @story_id;

-- name: SumLLMCallsByExecution :one
-- Same totals as SumLLMCallsByStory, for the calls of an execution.
SELECT count(*)::bigint AS calls,
    count(*) FILTER (WHERE (input_tokens IS NULL OR output_tokens IS NULL) AND est_method <> '')::bigint AS estimated_calls,
    COALESCE(sum(cost_usd), 0)::double precision AS cost_usd,
    COALESCE(sum(input_tokens), 0)::bigint AS input_tokens,
    COALESCE(sum(output_tokens), 0)::bigint AS output_tokens,
    COALESCE(sum(cache_read_tokens), 0)::bigint AS cache_read_tokens,
    COALESCE(sum(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
    COALESCE(sum(est_input_tokens), 0)::bigint AS est_input_tokens,
    COALESCE(sum(est_output_tokens), 0)::bigint AS est_output_tokens,
    COALESCE(sum(COALESCE(input_tokens, est_input_tokens)), 0)::bigint AS combined_input_tokens,
    COALESCE(sum(COALESCE(output_tokens, est_output_tokens)), 0)::bigint AS combined_output_tokens,
    COALESCE(sum(duration_ms), 0)::bigint AS duration_ms
FROM llm_calls WHERE execution_id = @execution_id;

-- name: DeleteLLMCallsByStory :exec
DELETE FROM llm_calls WHERE llm_calls.story_id = @story_id::text OR run_id IN (SELECT runs.id FROM runs WHERE runs.story_id = @story_id::text);

-- name: InsertCommandRun :exec
-- The write is an upsert by lease. A resend overwrites command, outcome and
-- classification, and keeps the stored value where it carries NULL (exit code)
-- or the empty default (execution, step, task, operation, dir, target commit and
-- diagnostic), and keeps the earliest start, as InsertLLMCall does.
INSERT INTO command_runs (story_id, execution_id, run_id, step_attempt_id, work_item_id, lease_attempt, step_id,
    task_id, operation_id, command, dir, target_commit, exit_code, outcome, classification, diagnostic,
    started_at, ended_at)
VALUES (@story_id, @execution_id, @run_id, @step_attempt_id, @work_item_id, @lease_attempt, @step_id,
    @task_id, @operation_id, @command, @dir, @target_commit, @exit_code, @outcome, @classification, @diagnostic,
    @started_at, @ended_at)
ON CONFLICT (work_item_id, lease_attempt) DO UPDATE SET
    story_id = EXCLUDED.story_id,
    execution_id = COALESCE(NULLIF(EXCLUDED.execution_id, ''), command_runs.execution_id),
    run_id = EXCLUDED.run_id,
    step_attempt_id = EXCLUDED.step_attempt_id,
    step_id = COALESCE(NULLIF(EXCLUDED.step_id, ''), command_runs.step_id),
    task_id = COALESCE(NULLIF(EXCLUDED.task_id, ''), command_runs.task_id),
    operation_id = COALESCE(NULLIF(EXCLUDED.operation_id, ''), command_runs.operation_id),
    command = EXCLUDED.command,
    dir = COALESCE(NULLIF(EXCLUDED.dir, ''), command_runs.dir),
    target_commit = COALESCE(NULLIF(EXCLUDED.target_commit, ''), command_runs.target_commit),
    exit_code = COALESCE(EXCLUDED.exit_code, command_runs.exit_code),
    outcome = EXCLUDED.outcome,
    classification = EXCLUDED.classification,
    diagnostic = COALESCE(NULLIF(EXCLUDED.diagnostic, ''), command_runs.diagnostic),
    started_at = LEAST(command_runs.started_at, EXCLUDED.started_at),
    ended_at = COALESCE(EXCLUDED.ended_at, command_runs.ended_at);

-- name: ListCommandRunsByStory :many
SELECT * FROM command_runs WHERE story_id = @story_id ORDER BY started_at, id;

-- name: ListCommandRunsByExecution :many
SELECT * FROM command_runs WHERE execution_id = @execution_id ORDER BY started_at, id;

-- name: ListCommandRunsByStepAttempt :many
SELECT * FROM command_runs WHERE step_attempt_id = @step_attempt_id ORDER BY started_at, id;

-- name: DeleteCommandRunsByStory :exec
DELETE FROM command_runs WHERE run_id IN (SELECT runs.id FROM runs WHERE runs.story_id = @story_id::text);

-- name: ListUntrackedRuns :many
-- The finished runs of a story (or of an execution, when execution_id is not empty) that
-- have no call and no command: they ran before the traceability, so only the
-- total of the run is known.
SELECT r.id, r.kind, r.execution_id, r.cost_usd, r.duration_ms, r.started_at, r.ended_at
FROM runs r
WHERE r.story_id = @story_id AND (@execution_id::text = '' OR r.execution_id = @execution_id::text)
  AND r.ended_at IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM llm_calls c WHERE c.run_id = r.id)
  AND NOT EXISTS (SELECT 1 FROM command_runs c WHERE c.run_id = r.id)
ORDER BY r.created_at, r.id;

-- name: ListTaskBudgetEventsByStory :many
SELECT * FROM task_budget_events WHERE story_id = @story_id ORDER BY execution_id, seq;

-- name: GetExecutionReq :one
SELECT req FROM executions WHERE id = @id;

-- name: GetExecutionStory :one
-- The story of an execution, from the execution or, failing that, from its runs.
SELECT story_id::text AS story_id FROM (
    SELECT story_id, 0 AS ord FROM executions WHERE executions.id = @execution_id
    UNION ALL
    SELECT story_id, 1 AS ord FROM runs WHERE runs.execution_id = @execution_id
) t ORDER BY ord LIMIT 1;

-- name: LatestLLMCallBySession :one
-- The latest call of a story that spoke in the agent session, before the
-- given moment and not the one of the work item itself: the call a resumed
-- call continues.
SELECT id FROM llm_calls
WHERE story_id = @story_id AND agent_session_id = @session_id::text AND @session_id::text <> ''
  AND work_item_id <> @work_item_id AND started_at <= @before
ORDER BY started_at DESC, id DESC LIMIT 1;

-- name: LatestLLMCallByRole :one
-- The latest call of a role in a story, before the given moment and not the
-- one of the work item itself.
SELECT id FROM llm_calls
WHERE story_id = @story_id AND role = @role AND work_item_id <> @work_item_id AND started_at <= @before
ORDER BY started_at DESC, id DESC LIMIT 1;

-- name: GetLLMCallIDByRun :one
SELECT id FROM llm_calls WHERE run_id = @run_id ORDER BY id LIMIT 1;

-- name: LatestLLMCallByWorkItem :one
-- The latest call of a work item: the call a correction of that work item
-- answers.
SELECT id FROM llm_calls WHERE work_item_id = @work_item_id ORDER BY lease_attempt DESC, id DESC LIMIT 1;

-- name: LatestLLMCallBeforeAttempt :one
-- The call of the attempt before lease_attempt of a work item: the one a
-- retry of that work item continues when it resumes the session.
SELECT id FROM llm_calls WHERE work_item_id = @work_item_id AND lease_attempt < @lease_attempt
ORDER BY lease_attempt DESC, id DESC LIMIT 1;
