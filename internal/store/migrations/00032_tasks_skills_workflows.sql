-- +goose Up
-- Tasks, skills and workflows: what the platform called units, prompts and
-- flows until now. Renames only: tables, columns, constraints, indexes and the
-- sequence keep their data and their definition. The values of the id columns
-- ("UB-...", "I-...") and the JSON documents (the plan tree inside
-- plan_versions.tasks, the published skills and workflows) are not touched:
-- the code reads them with both names. Neither are the texts stored as
-- enumerations ('publish_unit' in merge_reports) nor the prompt_sha256,
-- prompt_ref and prompt_sent columns of llm_calls and runs, which describe the
-- prompt that was sent to a model, not the skill.
ALTER TABLE prompt_blobs RENAME TO skill_blobs;
ALTER TABLE prompt_templates RENAME TO skills;
ALTER TABLE prompt_versions RENAME TO skill_versions;
ALTER TABLE flows RENAME TO workflows;
ALTER TABLE flow_versions RENAME TO workflow_versions;
ALTER TABLE unit_branches RENAME TO task_branches;
ALTER TABLE unit_budget_events RENAME TO task_budget_events;
ALTER TABLE unit_selection_events RENAME TO task_selection_events;
ALTER TABLE unit_selections RENAME TO task_selections;
ALTER SEQUENCE unit_selection_events_id_seq RENAME TO task_selection_events_id_seq;

ALTER TABLE command_runs RENAME COLUMN unit_id TO task_id;
ALTER TABLE llm_calls RENAME COLUMN unit_id TO task_id;
ALTER TABLE step_attempts RENAME COLUMN unit_id TO task_id;
ALTER TABLE task_branches RENAME COLUMN unit_id TO task_id;
ALTER TABLE task_budget_events RENAME COLUMN unit_id TO task_id;
ALTER TABLE task_selection_events RENAME COLUMN unit_id TO task_id;
ALTER TABLE task_selections RENAME COLUMN unit_id TO task_id;
ALTER TABLE plan_versions RENAME COLUMN units TO tasks;
ALTER TABLE workflow_versions RENAME COLUMN flow_id TO workflow_id;
ALTER TABLE stories RENAME COLUMN flow_id TO workflow_id;
ALTER TABLE space RENAME COLUMN default_flow_id TO default_workflow_id;
ALTER TABLE space RENAME COLUMN elaboration_prompt_key TO elaboration_skill_key;
ALTER TABLE story_chats RENAME COLUMN prompt_key TO skill_key;
ALTER TABLE story_chats RENAME COLUMN prompt_version TO skill_version;
ALTER TABLE story_chats RENAME COLUMN prompt_sha256 TO skill_sha256;

ALTER TABLE workflows RENAME CONSTRAINT flows_check TO workflows_check;
ALTER TABLE workflows RENAME CONSTRAINT flows_name_check TO workflows_name_check;
ALTER TABLE workflows RENAME CONSTRAINT flows_pkey TO workflows_pkey;
ALTER TABLE workflows RENAME CONSTRAINT flows_space_id_fkey TO workflows_space_id_fkey;
ALTER TABLE workflow_versions RENAME CONSTRAINT flow_versions_check TO workflow_versions_check;
ALTER TABLE workflow_versions RENAME CONSTRAINT flow_versions_flow_id_fkey TO workflow_versions_workflow_id_fkey;
ALTER TABLE workflow_versions RENAME CONSTRAINT flow_versions_pkey TO workflow_versions_pkey;
ALTER TABLE workflow_versions RENAME CONSTRAINT flow_versions_status_check TO workflow_versions_status_check;
ALTER TABLE workflow_versions RENAME CONSTRAINT flow_versions_version_check TO workflow_versions_version_check;
ALTER TABLE skill_blobs RENAME CONSTRAINT prompt_blobs_pkey TO skill_blobs_pkey;
ALTER TABLE skills RENAME CONSTRAINT prompt_templates_key_check TO skills_key_check;
ALTER TABLE skills RENAME CONSTRAINT prompt_templates_name_check TO skills_name_check;
ALTER TABLE skills RENAME CONSTRAINT prompt_templates_pkey TO skills_pkey;
ALTER TABLE skills RENAME CONSTRAINT prompt_templates_role_check TO skills_role_check;
ALTER TABLE skill_versions RENAME CONSTRAINT prompt_versions_check TO skill_versions_check;
ALTER TABLE skill_versions RENAME CONSTRAINT prompt_versions_key_fkey TO skill_versions_key_fkey;
ALTER TABLE skill_versions RENAME CONSTRAINT prompt_versions_pkey TO skill_versions_pkey;
ALTER TABLE skill_versions RENAME CONSTRAINT prompt_versions_schema_sha256_fkey TO skill_versions_schema_sha256_fkey;
ALTER TABLE skill_versions RENAME CONSTRAINT prompt_versions_sha256_fkey TO skill_versions_sha256_fkey;
ALTER TABLE skill_versions RENAME CONSTRAINT prompt_versions_status_check TO skill_versions_status_check;
ALTER TABLE skill_versions RENAME CONSTRAINT prompt_versions_version_check TO skill_versions_version_check;
ALTER TABLE stories RENAME CONSTRAINT stories_flow_id_fkey TO stories_workflow_id_fkey;
ALTER TABLE space RENAME CONSTRAINT space_default_flow_id_fkey TO space_default_workflow_id_fkey;
ALTER TABLE space RENAME CONSTRAINT space_elaboration_prompt_key_fkey TO space_elaboration_skill_key_fkey;
ALTER TABLE story_chats RENAME CONSTRAINT story_chats_prompt_sha256_fkey TO story_chats_skill_sha256_fkey;
ALTER TABLE story_chats RENAME CONSTRAINT story_chats_prompt_version_check TO story_chats_skill_version_check;
ALTER TABLE task_branches RENAME CONSTRAINT unit_branches_name_check TO task_branches_name_check;
ALTER TABLE task_branches RENAME CONSTRAINT unit_branches_pkey TO task_branches_pkey;
ALTER TABLE task_branches RENAME CONSTRAINT unit_branches_status_check TO task_branches_status_check;
ALTER TABLE task_branches RENAME CONSTRAINT unit_branches_story_branch_id_fkey TO task_branches_story_branch_id_fkey;
ALTER TABLE task_budget_events RENAME CONSTRAINT unit_budget_events_dimension_check TO task_budget_events_dimension_check;
ALTER TABLE task_budget_events RENAME CONSTRAINT unit_budget_events_execution_id_fkey TO task_budget_events_execution_id_fkey;
ALTER TABLE task_budget_events RENAME CONSTRAINT unit_budget_events_kind_check TO task_budget_events_kind_check;
ALTER TABLE task_budget_events RENAME CONSTRAINT unit_budget_events_pkey TO task_budget_events_pkey;
ALTER TABLE task_budget_events RENAME CONSTRAINT unit_budget_events_seq_check TO task_budget_events_seq_check;
ALTER TABLE task_selection_events RENAME CONSTRAINT unit_selection_events_kind_check TO task_selection_events_kind_check;
ALTER TABLE task_selection_events RENAME CONSTRAINT unit_selection_events_pkey TO task_selection_events_pkey;
ALTER TABLE task_selection_events RENAME CONSTRAINT unit_selection_events_story_id_plan_version_unit_id_fkey TO task_selection_events_story_id_plan_version_task_id_fkey;
ALTER TABLE task_selections RENAME CONSTRAINT unit_selections_pkey TO task_selections_pkey;
ALTER TABLE task_selections RENAME CONSTRAINT unit_selections_status_check TO task_selections_status_check;
ALTER TABLE task_selections RENAME CONSTRAINT unit_selections_story_id_plan_version_fkey TO task_selections_story_id_plan_version_fkey;

ALTER INDEX flow_versions_draft RENAME TO workflow_versions_draft;
ALTER INDEX flows_global_default RENAME TO workflows_global_default;
ALTER INDEX flows_name RENAME TO workflows_name;
ALTER INDEX prompt_versions_draft RENAME TO skill_versions_draft;
ALTER INDEX stories_flow RENAME TO stories_workflow;
ALTER INDEX unit_branches_execution_unit RENAME TO task_branches_execution_task;
ALTER INDEX unit_branches_name RENAME TO task_branches_name;
ALTER INDEX unit_branches_story_branch RENAME TO task_branches_story_branch;
ALTER INDEX unit_budget_events_story RENAME TO task_budget_events_story;
ALTER INDEX unit_selection_events_unit RENAME TO task_selection_events_task;

-- The immutability of the published versions: the triggers are recreated on
-- the renamed tables under their new names. The function is the same.
DROP TRIGGER prompt_versions_immutable ON skill_versions;
CREATE TRIGGER skill_versions_immutable BEFORE UPDATE OR DELETE ON skill_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_published_change();
DROP TRIGGER flow_versions_immutable ON workflow_versions;
CREATE TRIGGER workflow_versions_immutable BEFORE UPDATE OR DELETE ON workflow_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_published_change();

-- The reporter writes the report of a task.
ALTER TABLE llm_calls DROP CONSTRAINT llm_calls_role_check;
ALTER TABLE llm_calls ADD CONSTRAINT llm_calls_role_check
    CHECK (role IN ('elaborator', 'planner', 'reviewer', 'executor', 'adversary', 'resolver', 'reporter'));

-- +goose Down
-- A call of the reporter has no role in the old schema: rolling back fails
-- while llm_calls has one, instead of losing or disguising it.
ALTER TABLE llm_calls DROP CONSTRAINT llm_calls_role_check;
ALTER TABLE llm_calls ADD CONSTRAINT llm_calls_role_check
    CHECK (role IN ('elaborator', 'planner', 'reviewer', 'executor', 'adversary', 'resolver'));

DROP TRIGGER workflow_versions_immutable ON workflow_versions;
CREATE TRIGGER flow_versions_immutable BEFORE UPDATE OR DELETE ON workflow_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_published_change();
DROP TRIGGER skill_versions_immutable ON skill_versions;
CREATE TRIGGER prompt_versions_immutable BEFORE UPDATE OR DELETE ON skill_versions
    FOR EACH ROW EXECUTE FUNCTION forbid_published_change();

ALTER INDEX task_selection_events_task RENAME TO unit_selection_events_unit;
ALTER INDEX task_budget_events_story RENAME TO unit_budget_events_story;
ALTER INDEX task_branches_story_branch RENAME TO unit_branches_story_branch;
ALTER INDEX task_branches_name RENAME TO unit_branches_name;
ALTER INDEX task_branches_execution_task RENAME TO unit_branches_execution_unit;
ALTER INDEX stories_workflow RENAME TO stories_flow;
ALTER INDEX skill_versions_draft RENAME TO prompt_versions_draft;
ALTER INDEX workflows_name RENAME TO flows_name;
ALTER INDEX workflows_global_default RENAME TO flows_global_default;
ALTER INDEX workflow_versions_draft RENAME TO flow_versions_draft;

ALTER TABLE task_selections RENAME CONSTRAINT task_selections_story_id_plan_version_fkey TO unit_selections_story_id_plan_version_fkey;
ALTER TABLE task_selections RENAME CONSTRAINT task_selections_status_check TO unit_selections_status_check;
ALTER TABLE task_selections RENAME CONSTRAINT task_selections_pkey TO unit_selections_pkey;
ALTER TABLE task_selection_events RENAME CONSTRAINT task_selection_events_story_id_plan_version_task_id_fkey TO unit_selection_events_story_id_plan_version_unit_id_fkey;
ALTER TABLE task_selection_events RENAME CONSTRAINT task_selection_events_pkey TO unit_selection_events_pkey;
ALTER TABLE task_selection_events RENAME CONSTRAINT task_selection_events_kind_check TO unit_selection_events_kind_check;
ALTER TABLE task_budget_events RENAME CONSTRAINT task_budget_events_seq_check TO unit_budget_events_seq_check;
ALTER TABLE task_budget_events RENAME CONSTRAINT task_budget_events_pkey TO unit_budget_events_pkey;
ALTER TABLE task_budget_events RENAME CONSTRAINT task_budget_events_kind_check TO unit_budget_events_kind_check;
ALTER TABLE task_budget_events RENAME CONSTRAINT task_budget_events_execution_id_fkey TO unit_budget_events_execution_id_fkey;
ALTER TABLE task_budget_events RENAME CONSTRAINT task_budget_events_dimension_check TO unit_budget_events_dimension_check;
ALTER TABLE task_branches RENAME CONSTRAINT task_branches_story_branch_id_fkey TO unit_branches_story_branch_id_fkey;
ALTER TABLE task_branches RENAME CONSTRAINT task_branches_status_check TO unit_branches_status_check;
ALTER TABLE task_branches RENAME CONSTRAINT task_branches_pkey TO unit_branches_pkey;
ALTER TABLE task_branches RENAME CONSTRAINT task_branches_name_check TO unit_branches_name_check;
ALTER TABLE story_chats RENAME CONSTRAINT story_chats_skill_version_check TO story_chats_prompt_version_check;
ALTER TABLE story_chats RENAME CONSTRAINT story_chats_skill_sha256_fkey TO story_chats_prompt_sha256_fkey;
ALTER TABLE space RENAME CONSTRAINT space_elaboration_skill_key_fkey TO space_elaboration_prompt_key_fkey;
ALTER TABLE space RENAME CONSTRAINT space_default_workflow_id_fkey TO space_default_flow_id_fkey;
ALTER TABLE stories RENAME CONSTRAINT stories_workflow_id_fkey TO stories_flow_id_fkey;
ALTER TABLE skill_versions RENAME CONSTRAINT skill_versions_version_check TO prompt_versions_version_check;
ALTER TABLE skill_versions RENAME CONSTRAINT skill_versions_status_check TO prompt_versions_status_check;
ALTER TABLE skill_versions RENAME CONSTRAINT skill_versions_sha256_fkey TO prompt_versions_sha256_fkey;
ALTER TABLE skill_versions RENAME CONSTRAINT skill_versions_schema_sha256_fkey TO prompt_versions_schema_sha256_fkey;
ALTER TABLE skill_versions RENAME CONSTRAINT skill_versions_pkey TO prompt_versions_pkey;
ALTER TABLE skill_versions RENAME CONSTRAINT skill_versions_key_fkey TO prompt_versions_key_fkey;
ALTER TABLE skill_versions RENAME CONSTRAINT skill_versions_check TO prompt_versions_check;
ALTER TABLE skills RENAME CONSTRAINT skills_role_check TO prompt_templates_role_check;
ALTER TABLE skills RENAME CONSTRAINT skills_pkey TO prompt_templates_pkey;
ALTER TABLE skills RENAME CONSTRAINT skills_name_check TO prompt_templates_name_check;
ALTER TABLE skills RENAME CONSTRAINT skills_key_check TO prompt_templates_key_check;
ALTER TABLE skill_blobs RENAME CONSTRAINT skill_blobs_pkey TO prompt_blobs_pkey;
ALTER TABLE workflow_versions RENAME CONSTRAINT workflow_versions_version_check TO flow_versions_version_check;
ALTER TABLE workflow_versions RENAME CONSTRAINT workflow_versions_status_check TO flow_versions_status_check;
ALTER TABLE workflow_versions RENAME CONSTRAINT workflow_versions_pkey TO flow_versions_pkey;
ALTER TABLE workflow_versions RENAME CONSTRAINT workflow_versions_workflow_id_fkey TO flow_versions_flow_id_fkey;
ALTER TABLE workflow_versions RENAME CONSTRAINT workflow_versions_check TO flow_versions_check;
ALTER TABLE workflows RENAME CONSTRAINT workflows_space_id_fkey TO flows_space_id_fkey;
ALTER TABLE workflows RENAME CONSTRAINT workflows_pkey TO flows_pkey;
ALTER TABLE workflows RENAME CONSTRAINT workflows_name_check TO flows_name_check;
ALTER TABLE workflows RENAME CONSTRAINT workflows_check TO flows_check;

ALTER TABLE story_chats RENAME COLUMN skill_sha256 TO prompt_sha256;
ALTER TABLE story_chats RENAME COLUMN skill_version TO prompt_version;
ALTER TABLE story_chats RENAME COLUMN skill_key TO prompt_key;
ALTER TABLE space RENAME COLUMN elaboration_skill_key TO elaboration_prompt_key;
ALTER TABLE space RENAME COLUMN default_workflow_id TO default_flow_id;
ALTER TABLE stories RENAME COLUMN workflow_id TO flow_id;
ALTER TABLE workflow_versions RENAME COLUMN workflow_id TO flow_id;
ALTER TABLE plan_versions RENAME COLUMN tasks TO units;
ALTER TABLE task_selections RENAME COLUMN task_id TO unit_id;
ALTER TABLE task_selection_events RENAME COLUMN task_id TO unit_id;
ALTER TABLE task_budget_events RENAME COLUMN task_id TO unit_id;
ALTER TABLE task_branches RENAME COLUMN task_id TO unit_id;
ALTER TABLE step_attempts RENAME COLUMN task_id TO unit_id;
ALTER TABLE llm_calls RENAME COLUMN task_id TO unit_id;
ALTER TABLE command_runs RENAME COLUMN task_id TO unit_id;

ALTER SEQUENCE task_selection_events_id_seq RENAME TO unit_selection_events_id_seq;
ALTER TABLE task_selections RENAME TO unit_selections;
ALTER TABLE task_selection_events RENAME TO unit_selection_events;
ALTER TABLE task_budget_events RENAME TO unit_budget_events;
ALTER TABLE task_branches RENAME TO unit_branches;
ALTER TABLE workflow_versions RENAME TO flow_versions;
ALTER TABLE workflows RENAME TO flows;
ALTER TABLE skill_versions RENAME TO prompt_versions;
ALTER TABLE skills RENAME TO prompt_templates;
ALTER TABLE skill_blobs RENAME TO prompt_blobs;
