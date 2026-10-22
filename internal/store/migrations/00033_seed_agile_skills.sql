-- +goose Up
-- New versions of the seeded skills in the agile vocabulary: story, task and
-- the template variables {{task.*}}, {{previous_tasks}} and {{story_tip}}. The
-- text of each one is the published text of the previous version with the
-- words and variables replaced, so the two only differ in the vocabulary; the
-- elaboration skill also states what a complete story is. The previous
-- versions stay published and untouched (the executions that pinned them keep
-- them); the latest published version is the default for new ones.

INSERT INTO skill_blobs (sha256, name, content)
SELECT encode(sha256(convert_to(content, 'UTF8')), 'hex'), name, content
FROM (
    SELECT s.key || '@' || (s.next)::text AS name,
           CASE WHEN s.key = 'idea-elaboration' THEN
               replace(t.content,
                   'with context, goal, decisions, scope and what is out of scope.',
                   'with context, goal, decisions, scope, what is out of scope and acceptance criteria. It is a complete story: do not split it into tasks and do not plan how to implement it.')
           ELSE t.content END AS content
    FROM (VALUES ('implementer', 1, 2), ('implementer-fix', 1, 2), ('adversary', 1, 2),
                 ('conflict-resolver', 2, 3), ('idea-elaboration', 1, 2)) AS s (key, prev, next)
    JOIN skill_versions v ON v.key = s.key AND v.version = s.prev
    JOIN skill_blobs b ON b.sha256 = v.sha256
    CROSS JOIN LATERAL (SELECT
        regexp_replace(regexp_replace(regexp_replace(regexp_replace(regexp_replace(regexp_replace(regexp_replace(
            replace(replace(b.content, 'previous_units', 'previous_tasks'), 'idea_tip', 'story_tip'),
            '\yan idea\y', 'a story', 'g'),
            '\yideas\y', 'stories', 'g'),
            '\yidea\y', 'story', 'g'),
            '\yUnits\y', 'Tasks', 'g'),
            '\yunits\y', 'tasks', 'g'),
            '\yUnit\y', 'Task', 'g'),
            '\yunit\y', 'task', 'g') AS content) t
) AS seed;

INSERT INTO skill_versions (key, version, status, sha256, schema_sha256, published_at)
SELECT s.key, s.next, 'published', nb.sha256, v.schema_sha256, now()
FROM (VALUES ('implementer', 1, 2), ('implementer-fix', 1, 2), ('adversary', 1, 2),
             ('conflict-resolver', 2, 3), ('idea-elaboration', 1, 2)) AS s (key, prev, next)
JOIN skill_versions v ON v.key = s.key AND v.version = s.prev
JOIN skill_blobs nb ON nb.name = s.key || '@' || s.next::text;

UPDATE skills SET name = 'Implementador de Task' WHERE key = 'implementer' AND name = 'Implementador de unidad';

-- +goose Down
-- The published versions are immutable: lift the trigger just to roll back.
ALTER TABLE skill_versions DISABLE TRIGGER skill_versions_immutable;
DELETE FROM skill_versions
WHERE (key, version) IN (('implementer', 2), ('implementer-fix', 2), ('adversary', 2),
                         ('conflict-resolver', 3), ('idea-elaboration', 2));
ALTER TABLE skill_versions ENABLE TRIGGER skill_versions_immutable;
DELETE FROM skill_blobs
WHERE name IN ('implementer@2', 'implementer-fix@2', 'adversary@2', 'conflict-resolver@3', 'idea-elaboration@2');
UPDATE skills SET name = 'Implementador de unidad' WHERE key = 'implementer' AND name = 'Implementador de Task';
