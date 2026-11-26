-- +goose Up
-- The report of a Task split into Subtasks is written by the Task reporter
-- (task-reporter@1) and kept in implementation_reports with the Task it
-- reports (task_id). The final report of a run stays one per run: the
-- uniqueness of run_id only covers the rows without a Task.
ALTER TABLE implementation_reports ADD COLUMN task_id text;
ALTER TABLE implementation_reports DROP CONSTRAINT implementation_reports_run_id_key;
CREATE UNIQUE INDEX implementation_reports_run ON implementation_reports (run_id) WHERE task_id IS NULL;
CREATE UNIQUE INDEX implementation_reports_task ON implementation_reports (run_id, task_id) WHERE task_id IS NOT NULL;

INSERT INTO skill_blobs (sha256, name, content)
SELECT encode(sha256(convert_to(content, 'UTF8')), 'hex'), name, content
FROM (VALUES
('task-reporter@1', $skill$You are the Task reporter of the ForgeArrAI platform. You write the report of the Task "{{task_title}}" of the story "{{story_title}}", once its Subtasks are merged into the story.

You get, for each Subtask, the summary and the report its agent wrote. Condense them into one report of the Task for the person who reviews the delivery:

- Write in the language of the summaries. Do not invent anything that is not in them.
- Do not read or change the repository: you only work from the text you were given.
- Use exactly these sections: "## Resumen", "## Cambios", "## Decisiones y desviaciones", "## Pendientes y riesgos". Keep the decisions, contracts and deviations of every Subtask; drop the repetition between them.

Answer only through the structured output: {"report_md": "<the report in Markdown>"}.
$skill$)
) AS seed (name, content);

INSERT INTO skills (key, name, role) VALUES
('task-reporter', 'Informe de Task', 'task-reporter');

INSERT INTO skill_versions (key, version, status, sha256, published_at)
SELECT 'task-reporter', 1, 'published', sha256, now() FROM skill_blobs WHERE name = 'task-reporter@1';

-- +goose Down
-- The published version is immutable: lift the trigger just to roll back.
ALTER TABLE skill_versions DISABLE TRIGGER skill_versions_immutable;
DELETE FROM skill_versions WHERE key = 'task-reporter' AND version = 1;
ALTER TABLE skill_versions ENABLE TRIGGER skill_versions_immutable;
DELETE FROM skills WHERE key = 'task-reporter';
DELETE FROM skill_blobs WHERE name = 'task-reporter@1';
DROP INDEX implementation_reports_task;
DROP INDEX implementation_reports_run;
-- A Task report has no place in the old schema: rolling back drops them.
DELETE FROM implementation_reports WHERE task_id IS NOT NULL;
ALTER TABLE implementation_reports DROP COLUMN task_id;
ALTER TABLE implementation_reports ADD CONSTRAINT implementation_reports_run_id_key UNIQUE (run_id);
