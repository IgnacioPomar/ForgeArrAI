-- Runner registry (devcontainers, instances, processes).

-- name: UpsertDevcontainer :exec
INSERT INTO devcontainers (id, first_seen, last_seen) VALUES (@id, @now, @now)
ON CONFLICT (id) DO UPDATE SET last_seen = excluded.last_seen;

-- name: GetRunnerInstanceForUpdate :one
SELECT * FROM runner_instances WHERE id = @id FOR UPDATE;

-- name: GetRunnerInstance :one
SELECT * FROM runner_instances WHERE id = @id;

-- The role of a registration replaces the stored one only when it is set.
-- name: UpsertRunnerInstance :exec
INSERT INTO runner_instances (id, devcontainer_id, working_copy_id, root_path, role, created_at, updated_at)
VALUES (@id, @devcontainer_id, @working_copy_id, @root_path, @role, @now, @now)
ON CONFLICT (id) DO UPDATE SET devcontainer_id = excluded.devcontainer_id, working_copy_id = excluded.working_copy_id,
    root_path = excluded.root_path, role = COALESCE(excluded.role, runner_instances.role), updated_at = excluded.updated_at;

-- name: SetRunnerInstanceProject :exec
UPDATE runner_instances SET project_id = @project_id, updated_at = @now WHERE id = @id;

-- LiveRunnerOfInstance returns a process of the instance that has not ended
-- and sent a heartbeat since @since.
-- name: LiveRunnerOfInstance :one
SELECT * FROM runner_processes
WHERE instance_id = @instance_id AND ended_at IS NULL AND last_heartbeat_at >= @since
ORDER BY started_at DESC, id DESC LIMIT 1;

-- An instance has one live runner (its lock): a new process ends the others.
-- name: EndInstanceRunners :exec
UPDATE runner_processes SET ended_at = @now WHERE instance_id = @instance_id AND ended_at IS NULL AND id <> @keep_id;

-- name: InsertRunnerProcess :exec
INSERT INTO runner_processes (id, instance_id, project_id, repo_key, repo, cwd, hostname, os, version, branch, commit, started_at, last_heartbeat_at)
VALUES (@id, @instance_id, @project_id, @repo_key, @repo, @cwd, @hostname, @os, @version, @branch, @commit, @now, @now)
ON CONFLICT (id) DO UPDATE SET project_id = excluded.project_id, repo_key = excluded.repo_key, repo = excluded.repo,
    cwd = excluded.cwd, hostname = excluded.hostname, os = excluded.os, version = excluded.version,
    branch = excluded.branch, commit = excluded.commit, last_heartbeat_at = excluded.last_heartbeat_at, ended_at = NULL
WHERE runner_processes.instance_id = excluded.instance_id;

-- name: GetRunnerProcess :one
SELECT * FROM runner_processes WHERE id = @id;

-- name: LatestRunnerOfInstance :one
SELECT * FROM runner_processes WHERE instance_id = @instance_id ORDER BY started_at DESC, id DESC LIMIT 1;

-- name: TouchRunnerProcess :one
UPDATE runner_processes SET activity = @activity, task = @task,
    branch = CASE WHEN @branch::text = '' THEN branch ELSE @branch::text END,
    commit = CASE WHEN @commit::text = '' THEN commit ELSE @commit::text END,
    project_id = @project_id, last_heartbeat_at = @now
WHERE id = @id AND ended_at IS NULL
RETURNING *;

-- name: EndRunnerProcess :exec
UPDATE runner_processes SET ended_at = @now WHERE id = @id AND ended_at IS NULL;

-- name: SetInstanceRunnersProject :exec
UPDATE runner_processes SET project_id = @project_id WHERE instance_id = @instance_id AND ended_at IS NULL;

-- PrimarySourceRepositories returns the primary source repository of every
-- notebook, oldest notebook first (it wins when several share a key).
-- name: PrimarySourceRepositories :many
SELECT r.space_id, r.url, s.name AS space_name FROM space_repository r JOIN space s ON s.id = r.space_id
WHERE r.role = 'source' AND r.is_primary
ORDER BY s.created_at, s.id;

-- AbsorbableSpaces are the active notebooks without a source repository.
-- name: AbsorbableSpaces :many
SELECT s.id, s.name FROM space s
WHERE s.status = 'active'
  AND NOT EXISTS (SELECT 1 FROM space_repository r WHERE r.space_id = s.id AND r.role = 'source')
ORDER BY lower(s.name), s.id;

-- LockRepositoryKeys serializes absorptions, so two of them cannot give the
-- same repository to two notebooks.
-- name: LockRepositoryKeys :exec
SELECT pg_advisory_xact_lock(hashtext('forgearrai.repository_keys'));

-- ListRunnerProcesses returns the latest process of every instance with its
-- instance, filtered by project (or unassigned), skipping processes that
-- ended or stopped beating before @since.
-- name: ListRunnerProcesses :many
WITH latest AS (
    SELECT DISTINCT ON (p.instance_id)
        p.id, p.instance_id, p.project_id, p.repo_key, p.repo, p.cwd, p.hostname, p.os, p.version, p.activity, p.task,
        p.branch, p.commit, p.started_at, p.last_heartbeat_at, p.ended_at,
        i.devcontainer_id, i.working_copy_id, i.root_path, i.role, i.project_id AS bound_project_id
    FROM runner_processes p JOIN runner_instances i ON i.id = p.instance_id
    ORDER BY p.instance_id, p.started_at DESC, p.id DESC
)
SELECT * FROM latest
WHERE (sqlc.narg(project_id)::uuid IS NULL OR project_id = sqlc.narg(project_id)::uuid OR bound_project_id = sqlc.narg(project_id)::uuid)
  AND (NOT @unassigned::bool OR project_id IS NULL)
  AND COALESCE(ended_at, last_heartbeat_at) >= @since
ORDER BY devcontainer_id, working_copy_id, instance_id;
