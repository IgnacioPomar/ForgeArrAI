-- name: InsertIdeaBranch :exec
INSERT INTO idea_branches (id, idea_id, execution_id, generation, name, target, base_sha, tip_sha, status, created_at, updated_at)
VALUES (@id, @idea_id, @execution_id, @generation, @name, @target, @base_sha, @tip_sha, @status, @created_at, @created_at);

-- name: GetIdeaBranch :one
SELECT * FROM idea_branches WHERE id = @id;

-- name: GetIdeaBranchForUpdate :one
SELECT * FROM idea_branches WHERE id = @id FOR UPDATE;

-- name: ListIdeaBranches :many
-- Generations of an idea, oldest first.
SELECT * FROM idea_branches WHERE idea_id = @idea_id ORDER BY generation;

-- name: GetCurrentIdeaBranch :one
-- The latest generation of an idea.
SELECT * FROM idea_branches WHERE idea_id = @idea_id ORDER BY generation DESC LIMIT 1;

-- name: IdeaBranchNameTaken :one
-- Whether a branch of that name still exists in the repository: the server
-- disambiguates the name of a new idea branch against them.
SELECT EXISTS (SELECT 1 FROM idea_branches WHERE name = @name AND status <> 'cleaned') AS taken;

-- name: AdvanceIdeaBranchTip :execrows
-- Compare-and-swap of the published tip of the idea.
UPDATE idea_branches SET tip_sha = @new_tip, updated_at = @updated_at
WHERE id = @id AND tip_sha = @expected_tip;

-- name: SetIdeaBranchStatus :exec
UPDATE idea_branches SET status = @status, updated_at = @updated_at WHERE id = @id;

-- name: AcquireIdeaBranchLease :execrows
-- Takes the lease when it is free, expired or already the owner's.
UPDATE idea_branches SET lease_owner = @owner, lease_expires_at = @expires_at, updated_at = @now
WHERE id = @id AND (lease_owner = '' OR lease_owner = @owner OR lease_expires_at < @now);

-- name: ReleaseIdeaBranchLease :exec
UPDATE idea_branches SET lease_owner = '', lease_expires_at = NULL, updated_at = @now
WHERE id = @id AND lease_owner = @owner;

-- name: InsertUnitBranch :exec
INSERT INTO unit_branches (id, idea_branch_id, execution_id, unit_id, name, base_sha, tip_sha, status, created_at, updated_at)
VALUES (@id, @idea_branch_id, @execution_id, @unit_id, @name, @base_sha, @tip_sha, @status, @created_at, @created_at);

-- name: GetUnitBranch :one
SELECT * FROM unit_branches WHERE id = @id;

-- name: ListUnitBranches :many
-- Unit branches of an idea branch, oldest first.
SELECT * FROM unit_branches WHERE idea_branch_id = @idea_branch_id ORDER BY created_at, id;

-- name: ListExecutionUnitBranches :many
SELECT * FROM unit_branches WHERE execution_id = @execution_id ORDER BY created_at, id;

-- name: UnitBranchNameTaken :one
SELECT EXISTS (SELECT 1 FROM unit_branches WHERE name = @name AND status <> 'cleaned') AS taken;

-- name: SetUnitBranchTip :exec
UPDATE unit_branches SET tip_sha = @tip_sha, updated_at = @updated_at WHERE id = @id;

-- name: PublishUnitBranch :exec
-- The unit was squashed into the idea (or changed nothing): it keeps its
-- private tip and the resulting commit.
UPDATE unit_branches SET status = @status, tip_sha = @tip_sha, squash_commit = @squash_commit,
    private_ref = @private_ref, updated_at = @updated_at
WHERE id = @id;

-- name: SetUnitBranchStatus :exec
UPDATE unit_branches SET status = @status, updated_at = @updated_at WHERE id = @id;

-- name: InsertIntegrationOperation :exec
INSERT INTO integration_operations (id, idea_id, idea_branch_id, strategy, target, idea_tip, target_tip,
    status, idempotency_key, created_at, updated_at)
VALUES (@id, @idea_id, @idea_branch_id, @strategy, @target, @idea_tip, @target_tip,
    @status, @idempotency_key, @created_at, @created_at);

-- name: GetIntegrationOperation :one
SELECT * FROM integration_operations WHERE id = @id;

-- name: GetIntegrationOperationForUpdate :one
SELECT * FROM integration_operations WHERE id = @id FOR UPDATE;

-- name: ListIntegrationOperations :many
-- Operations of an idea, newest first.
SELECT * FROM integration_operations WHERE idea_id = @idea_id ORDER BY created_at DESC, id DESC;

-- name: GetInFlightIntegrationOperation :one
SELECT * FROM integration_operations
WHERE idea_id = @idea_id AND status IN ('preparing', 'resolving', 'ready', 'publishing');

-- name: GetIntegrationOperationByKey :one
SELECT * FROM integration_operations WHERE idea_id = @idea_id AND idempotency_key = @idempotency_key;

-- name: ListIntegrationOperationsInFlight :many
-- For the reconciliation after a restart.
SELECT * FROM integration_operations
WHERE status IN ('preparing', 'resolving', 'ready', 'publishing') ORDER BY created_at, id;

-- name: UpdateIntegrationOperation :execrows
-- Moves the operation on, raising its revision. The caller states the
-- revision it saw: another change in between updates nothing.
UPDATE integration_operations SET idea_tip = @idea_tip, target_tip = @target_tip, candidate_ref = @candidate_ref,
    candidate_sha = @candidate_sha, result_sha = @result_sha, status = @status, checkpoint = @checkpoint,
    reason = @reason, merge_report_id = @merge_report_id, revision = revision + 1,
    updated_at = @updated_at, completed_at = @completed_at
WHERE id = @id AND revision = @expected_revision;

-- name: StartIntegrationPublish :execrows
-- The candidate starts to be published: only from ready, at the revision the
-- caller saw and with the candidate it named.
UPDATE integration_operations SET status = 'publishing', publish_key = @publish_key, reason = '', revision = revision + 1,
    updated_at = @updated_at
WHERE id = @id AND status = 'ready' AND revision = @expected_revision AND candidate_sha = @candidate_sha;

-- name: AbortIntegrationPublish :execrows
-- A publication that could not start leaves the candidate ready again, and
-- its key free.
UPDATE integration_operations SET status = 'ready', publish_key = '', reason = @reason, revision = revision + 1,
    updated_at = @updated_at
WHERE id = @id AND status = 'publishing' AND publish_key = @publish_key;

-- name: SetIntegrationOperationReport :exec
-- Links the merge report of the operation once it exists. It names the
-- report of the operation, not a change of it: the revision stays.
UPDATE integration_operations SET merge_report_id = @merge_report_id
WHERE id = @id AND merge_report_id = '';

-- name: InsertMergeReport :exec
INSERT INTO merge_reports (id, idea_id, execution_id, operation, operation_id, status, outcome, report_id,
    content, content_md, narrative, created_at, finalized_at)
VALUES (@id, @idea_id, @execution_id, @operation, @operation_id, @status, @outcome, @report_id,
    @content, @content_md, @narrative, @created_at, @finalized_at);

-- name: GetMergeReport :one
SELECT * FROM merge_reports WHERE id = @id;

-- name: GetMergeReportByOperation :one
SELECT * FROM merge_reports WHERE operation = @operation AND operation_id = @operation_id;

-- name: ListMergeReports :many
-- Reports of an idea, newest first.
SELECT * FROM merge_reports WHERE idea_id = @idea_id ORDER BY created_at DESC, id DESC;

-- name: UpdateProvisionalMergeReport :execrows
-- A final report is immutable: only a provisional one is updated.
UPDATE merge_reports SET outcome = @outcome, content = @content, content_md = @content_md, narrative = @narrative
WHERE id = @id AND status = 'provisional';

-- name: FinalizeMergeReport :execrows
UPDATE merge_reports SET status = 'final', outcome = @outcome, content = @content, content_md = @content_md,
    narrative = @narrative, report_id = @report_id, finalized_at = @finalized_at
WHERE id = @id AND status = 'provisional';

-- name: UpsertIdeaCleanup :exec
INSERT INTO idea_cleanups (idea_id, state, error, updated_at)
VALUES (@idea_id, @state, @error, @updated_at)
ON CONFLICT (idea_id) DO UPDATE SET state = EXCLUDED.state, error = EXCLUDED.error, updated_at = EXCLUDED.updated_at;

-- name: GetIdeaCleanup :one
SELECT * FROM idea_cleanups WHERE idea_id = @idea_id;

-- name: InsertExecutionUrgentSkip :exec
INSERT INTO execution_urgent_skips (execution_id, enabled, actor, reason, created_at)
VALUES (@execution_id, @enabled, @actor, @reason, @created_at);

-- name: ListExecutionUrgentSkips :many
-- History of the switch, oldest first.
SELECT * FROM execution_urgent_skips WHERE execution_id = @execution_id ORDER BY id;

-- name: RecordIdeaBranchCreated :execrows
-- The runner created the branch: the effective name, the target it was
-- created from and the exact commit of the target. Recorded once; the tip is
-- then that commit.
UPDATE idea_branches SET name = @name, target = @target, base_sha = @base_sha, tip_sha = @base_sha, updated_at = @updated_at
WHERE id = @id AND base_sha = '';

-- name: RequestIdeaCleanup :exec
-- The idea was archived: its cleanup is pending, to be queued. A cleanup
-- already pending (queued or not) stays as it is.
INSERT INTO idea_cleanups (idea_id, state, error, operation_id, runner_id, updated_at)
VALUES (@idea_id, 'pending', '', '', '', @updated_at)
ON CONFLICT (idea_id) DO UPDATE SET state = 'pending', error = '', operation_id = '', runner_id = '', updated_at = EXCLUDED.updated_at
WHERE idea_cleanups.state <> 'pending';

-- name: GetIdeaCleanupForUpdate :one
SELECT * FROM idea_cleanups WHERE idea_id = @idea_id FOR UPDATE;

-- name: GetIdeaCleanupByOperation :one
SELECT * FROM idea_cleanups WHERE operation_id = @operation_id;

-- name: ListPendingIdeaCleanups :many
SELECT * FROM idea_cleanups WHERE state = 'pending' ORDER BY updated_at, idea_id;

-- name: WaitIdeaCleanup :exec
-- A pending cleanup that cannot be queued yet says why.
UPDATE idea_cleanups SET error = @error, updated_at = @updated_at
WHERE idea_id = @idea_id AND state = 'pending' AND operation_id = '' AND error <> @error;

-- name: StartIdeaCleanup :execrows
-- The pending cleanup is queued as the work item operation_id.
UPDATE idea_cleanups SET operation_id = @operation_id, runner_id = @runner_id, attempts = attempts + 1, error = '', updated_at = @updated_at
WHERE idea_id = @idea_id AND state = 'pending' AND operation_id = '';

-- name: FinishIdeaCleanup :execrows
-- The cleanup operation_id ended (operation_id '' for one never queued).
UPDATE idea_cleanups SET state = @state, error = @error, updated_at = @updated_at
WHERE idea_id = @idea_id AND state = 'pending' AND operation_id = @operation_id;

-- name: ListIdeaExecutionIDs :many
-- Tasks of an idea, oldest first: those of its implementation runs and of
-- its branches.
SELECT execution_id FROM (
    SELECT r.execution_id, r.created_at FROM runs r WHERE r.idea_id = @idea_id AND r.kind = 'implementation' AND r.execution_id <> ''
    UNION ALL
    SELECT b.execution_id, b.created_at FROM idea_branches b WHERE b.idea_id = @idea_id AND b.execution_id <> ''
) t
GROUP BY execution_id ORDER BY min(created_at), execution_id;

-- name: LatestPlanRunner :one
-- The runner of the latest planning run of an idea that one took: its
-- planning checkout lives there.
SELECT runner_id FROM runs WHERE idea_id = @idea_id AND kind IN ('plan', 'review') AND runner_id <> ''
ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: InsertIntegrationComment :one
INSERT INTO integration_comments (operation_id, author, body, kind, created_at)
VALUES (@operation_id, @author, @body, @kind, @created_at)
RETURNING *;

-- name: ListIntegrationComments :many
SELECT * FROM integration_comments WHERE operation_id = @operation_id ORDER BY id;

-- name: OverrideIntegrationOperation :execrows
-- A person accepts the candidate of an operation that failed its checks: it
-- goes back to ready (to be published), at the revision the caller saw and
-- with the candidate it named. Only a failed operation with a checked-out
-- candidate can be overridden.
UPDATE integration_operations SET status = 'ready', checkpoint = 'checked', reason = '', completed_at = NULL,
    override_by = @override_by, override_at = @override_at, override_reason = @override_reason,
    revision = revision + 1, updated_at = @updated_at
WHERE id = @id AND status = 'failed' AND revision = @expected_revision AND candidate_sha = @candidate_sha AND candidate_sha <> '';

-- name: UndoIntegrationOverride :execrows
-- The circuit could not apply the override: the operation is failed again.
UPDATE integration_operations SET status = 'failed', checkpoint = @checkpoint, reason = @reason, completed_at = @completed_at,
    override_by = '', override_at = NULL, override_reason = '', revision = revision + 1, updated_at = @updated_at
WHERE id = @id AND status = 'ready' AND override_by <> '';

-- name: ReopenIntegrationReport :execrows
-- The report of a failed operation that a person overrode is provisional
-- again until the operation ends; its content keeps the failure.
UPDATE merge_reports SET status = 'provisional', finalized_at = NULL
WHERE operation = 'integration' AND operation_id = @operation_id AND status = 'final' AND outcome = 'failed';
