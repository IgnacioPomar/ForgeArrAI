-- Work notebooks (spaces), their repositories and tags. Recursive queries
-- carry a CYCLE clause: a corrupt parent_id loop ends the recursion and is
-- reported in is_cycle instead of running forever.

-- name: InsertSpace :exec
INSERT INTO space (id, parent_id, type, name, slug, description, status, color, icon, created_at, updated_at)
VALUES (@id, @parent_id, @type, @name, @slug, @description, @status, @color, @icon, @now, @now);

-- name: GetSpace :one
SELECT * FROM space WHERE id = @id;

-- name: GetSpaceForUpdate :one
SELECT * FROM space WHERE id = @id FOR UPDATE;

-- name: UpdateSpace :exec
UPDATE space SET type = @type, name = @name, slug = @slug, description = @description, status = @status,
    color = @color, icon = @icon, updated_at = @updated_at
WHERE id = @id;

-- name: SetSpaceDefaultRisk :exec
UPDATE space SET default_risk = sqlc.narg(default_risk)::text, updated_at = @updated_at WHERE id = @id;

-- ResolveSpaceRisk returns the default risk of the closest notebook, from the
-- space up through its ancestors, that sets one; no row when none does.
-- name: ResolveSpaceRisk :one
WITH RECURSIVE anc (id, parent_id, default_risk, depth) AS (
    SELECT s.id, s.parent_id, s.default_risk, 0 FROM space s WHERE s.id = @id
    UNION ALL
    SELECT p.id, p.parent_id, p.default_risk, a.depth + 1 FROM space p JOIN anc a ON p.id = a.parent_id
) CYCLE id SET is_cycle USING path
SELECT default_risk::text AS default_risk FROM anc
WHERE default_risk IS NOT NULL AND NOT is_cycle
ORDER BY depth LIMIT 1;

-- name: SetSpaceParent :exec
UPDATE space SET parent_id = @parent_id, updated_at = @updated_at WHERE id = @id;

-- name: SetSpacesStatus :exec
UPDATE space SET status = @status, updated_at = @updated_at WHERE id = ANY(@ids::uuid[]);

-- name: DeleteSpace :exec
DELETE FROM space WHERE id = @id;

-- LockSpaceTree serializes changes of the tree shape (moves) for the rest of
-- the transaction, so two moves cannot each pass the cycle check against a
-- tree the other is changing.
-- name: LockSpaceTree :exec
SELECT pg_advisory_xact_lock(hashtext('forgearrai.space_tree'));

-- name: ListSpaceChildren :many
SELECT * FROM space WHERE parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)::uuid ORDER BY lower(name);

-- name: CountSpaceChildren :many
SELECT parent_id::uuid AS id, count(*)::int AS children FROM space
WHERE parent_id = ANY(@ids::uuid[]) GROUP BY parent_id;

-- name: CountSpaceStories :one
SELECT count(*)::int FROM stories WHERE space_id = @space_id;

-- SpaceSubtree returns the subtree under root_id (root included), or every
-- tree under the roots when root_id is null, by depth.
-- name: SpaceSubtree :many
WITH RECURSIVE tree (id, depth) AS (
    SELECT r.id, 0 FROM space r
    WHERE CASE WHEN sqlc.narg(root_id)::uuid IS NULL THEN r.parent_id IS NULL ELSE r.id = sqlc.narg(root_id)::uuid END
    UNION ALL
    SELECT c.id, t.depth + 1 FROM space c JOIN tree t ON c.parent_id = t.id
) CYCLE id SET is_cycle USING path
SELECT s.id, s.parent_id, s.type, s.name, s.slug, s.description, s.status, s.color, s.icon, s.created_at, s.updated_at,
    tree.depth::int AS depth, tree.is_cycle::bool AS is_cycle
FROM tree JOIN space s ON s.id = tree.id
ORDER BY tree.depth, lower(s.name);

-- SpaceAncestors returns the space and its ancestors, root first.
-- name: SpaceAncestors :many
WITH RECURSIVE anc (id, parent_id, depth) AS (
    SELECT s.id, s.parent_id, 0 FROM space s WHERE s.id = @id
    UNION ALL
    SELECT p.id, p.parent_id, a.depth + 1 FROM space p JOIN anc a ON p.id = a.parent_id
) CYCLE id SET is_cycle USING path
SELECT s.id, s.parent_id, s.type, s.name, s.slug, s.description, s.status, s.color, s.icon, s.created_at, s.updated_at,
    anc.depth::int AS depth, anc.is_cycle::bool AS is_cycle
FROM anc JOIN space s ON s.id = anc.id
ORDER BY anc.depth DESC;

-- name: InsertSpaceRepository :exec
INSERT INTO space_repository (id, space_id, role, url, default_branch, is_primary, label)
VALUES (@id, @space_id, @role, @url, @default_branch, @is_primary, @label);

-- name: GetSpaceRepository :one
SELECT * FROM space_repository WHERE id = @id AND space_id = @space_id;

-- name: ListSpaceRepositories :many
SELECT * FROM space_repository WHERE space_id = @space_id ORDER BY role, NOT is_primary, id;

-- name: UpdateSpaceRepository :exec
UPDATE space_repository SET role = @role, url = @url, default_branch = @default_branch, is_primary = @is_primary, label = @label
WHERE id = @id;

-- name: DeleteSpaceRepository :exec
DELETE FROM space_repository WHERE id = @id;

-- name: ClearPrimaryRepository :exec
UPDATE space_repository SET is_primary = false WHERE space_id = @space_id AND role = @role AND is_primary;

-- GetPrimaryRepository looks only at the space itself: repositories are not
-- inherited.
-- name: GetPrimaryRepository :one
SELECT * FROM space_repository WHERE space_id = @space_id AND role = @role AND is_primary;

-- name: SpacesWithPrimarySource :many
SELECT space_id FROM space_repository WHERE space_id = ANY(@ids::uuid[]) AND role = 'source' AND is_primary;

-- name: InsertTag :exec
INSERT INTO tag (id, name, color, created_at) VALUES (@id, @name, @color, @created_at);

-- name: GetTag :one
SELECT * FROM tag WHERE id = @id;

-- name: GetTagByName :one
SELECT * FROM tag WHERE lower(name) = lower(@name);

-- name: ListTags :many
SELECT * FROM tag WHERE lower(name) LIKE lower(@prefix) || '%' ORDER BY lower(name) LIMIT @max;

-- name: UpdateTag :exec
UPDATE tag SET name = @name, color = @color WHERE id = @id;

-- name: DeleteTag :exec
DELETE FROM tag WHERE id = @id;

-- name: AssignTag :exec
INSERT INTO space_tag (space_id, tag_id) VALUES (@space_id, @tag_id) ON CONFLICT DO NOTHING;

-- name: UnassignTag :exec
DELETE FROM space_tag WHERE space_id = @space_id AND tag_id = @tag_id;

-- name: TagsOfSpaces :many
SELECT st.space_id, t.id, t.name, t.color, t.created_at FROM space_tag st JOIN tag t ON t.id = st.tag_id
WHERE st.space_id = ANY(@ids::uuid[]) ORDER BY lower(t.name);

-- name: SpacesWithTag :many
SELECT space_id FROM space_tag WHERE tag_id = @tag_id;

-- name: SetSpaceElaborationPrompt :exec
UPDATE space SET elaboration_prompt_key = sqlc.narg(elaboration_prompt_key)::text, updated_at = @updated_at WHERE id = @id;

-- ResolveSpaceElaborationPrompt returns the elaboration prompt key of the
-- closest notebook, from the space up through its ancestors, that sets one;
-- no row when none does.
-- name: ResolveSpaceElaborationPrompt :one
WITH RECURSIVE anc (id, parent_id, elaboration_prompt_key, depth) AS (
    SELECT s.id, s.parent_id, s.elaboration_prompt_key, 0 FROM space s WHERE s.id = @id
    UNION ALL
    SELECT p.id, p.parent_id, p.elaboration_prompt_key, a.depth + 1 FROM space p JOIN anc a ON p.id = a.parent_id
) CYCLE id SET is_cycle USING path
SELECT elaboration_prompt_key::text AS elaboration_prompt_key FROM anc
WHERE elaboration_prompt_key IS NOT NULL AND NOT is_cycle
ORDER BY depth LIMIT 1;
