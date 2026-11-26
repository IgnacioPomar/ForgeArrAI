package contracts

import (
	"encoding/json"
	"slices"
	"strings"
)

// The protocol between the server and the runner is written with the agile
// vocabulary (story, task). A runner that does not announce CapabilityAgileV1
// speaks the old one (idea, unit): the server translates what it hands it
// (LegacyRunnerAction) and reads what it returns with the UnmarshalJSON of the
// types below, which accept both. The runner reads both formats too. This is
// compatibility of the internal protocol for one version, not an alias of the
// HTTP API.

// NormalizeRunnerKind returns the current name of an action kind.
func NormalizeRunnerKind(kind string) string {
	switch kind {
	case KindPublishTaskLegacy:
		return KindPublishTask
	case KindCleanupStoryLegacy:
		return KindCleanupStory
	}
	return kind
}

// LegacyRunnerKind returns the name an action kind has for a runner without
// CapabilityAgileV1.
func LegacyRunnerKind(kind string) string {
	switch kind {
	case KindPublishTask:
		return KindPublishTaskLegacy
	case KindCleanupStory:
		return KindCleanupStoryLegacy
	}
	return kind
}

// SpeaksAgile reports whether a runner that announced caps gets the agile
// format. A runner that announced none is offered any item, and is an old one.
func SpeaksAgile(caps []string) bool {
	return slices.Contains(caps, CapabilityAgileV1)
}

// legacyActionTop are the keys of the envelope of an action (RunnerAction)
// as the old runners know them. The execution of the story was a task there,
// and the task a unit: the renames are applied to the keys of an object all at
// once, so execution_id → task_id does not chain into task_id → unit_id.
var legacyActionTop = map[string]string{
	"execution_id":  "task_id",
	"story_id":      "idea_id",
	"publish_task":  "publish_unit",
	"cleanup_story": "cleanup_idea",
}

// legacyActionNested are the keys of the objects the envelope holds (the
// workspace, the specs).
var legacyActionNested = map[string]string{
	"story_id":            "idea_id",
	"story_branch":        "idea_branch",
	"story_tip":           "idea_tip",
	"story_tree":          "idea_tree",
	"story_base_sha":      "idea_base_sha",
	"story_expected_base": "idea_expected_base",
	"task":                "unit",
	"task_id":             "unit_id",
	"task_branch":         "unit_branch",
	"task_branches":       "unit_branches",
	"task_base":           "unit_base",
	"previous_tasks":      "previous_units",
	"tasks":               "units",
	"executions":          "tasks",
}

// legacyActionObjects are the keys of the envelope that hold an object of
// the nested vocabulary, by the key they have in the old format.
var legacyActionObjects = []string{"workspace", "agent", "tool", "integrate", "publish_unit", "sync_target",
	"integration_prepare", "integration_publish", "integration_cancel", "integration_adopt", "cleanup_idea", "resolve_conflicts"}

// LegacyRunnerAction renders a as the runners without CapabilityAgileV1 read
// it: the keys and kinds of the old vocabulary, and the hidden reference of
// the tip of a task under refs/forge/ideas/.
func LegacyRunnerAction(a RunnerAction) ([]byte, error) {
	if a.Agent != nil && a.Agent.Instructions != nil {
		// The old runners do not know the instructions file.
		agent := *a.Agent
		agent.Instructions = nil
		a.Agent = &agent
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	top = renameKeys(top, legacyActionTop)
	// The step is only renamed with the kind (the cleanup is its own step);
	// any other step id is the user's, and stays as it is.
	if kind, ok := stringField(top, "kind"); ok {
		if step, ok := stringField(top, "step_id"); ok && step == kind {
			top["step_id"], _ = json.Marshal(LegacyRunnerKind(kind))
		}
		top["kind"], _ = json.Marshal(LegacyRunnerKind(kind))
	}
	for _, key := range legacyActionObjects {
		obj, ok := top[key]
		if !ok {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(obj, &fields) != nil {
			continue
		}
		fields = renameKeys(fields, legacyActionNested)
		if ref, ok := stringField(fields, "private_ref"); ok {
			fields["private_ref"], _ = json.Marshal(LegacyPrivateRef(ref))
		}
		if cands, ok := fields["candidates"]; ok {
			var list []map[string]json.RawMessage
			if json.Unmarshal(cands, &list) == nil {
				for i := range list {
					list[i] = renameKeys(list[i], legacyActionNested)
				}
				fields["candidates"], _ = json.Marshal(list)
			}
		}
		if top[key], err = json.Marshal(fields); err != nil {
			return nil, err
		}
	}
	if plan, ok := top["plan"]; ok {
		var fields map[string]json.RawMessage
		if json.Unmarshal(plan, &fields) == nil && fields["output_schema"] != nil {
			fields["output_schema"] = legacyPlanSchema(fields["output_schema"])
			if raw, ok := fields["legacy"]; ok {
				var prompts LegacyPlanPrompts
				if json.Unmarshal(raw, &prompts) == nil {
					for key, text := range map[string]string{"prompt": prompts.Prompt, "stateless_prompt": prompts.StatelessPrompt, "system_prompt": prompts.SystemPrompt} {
						fields[key], _ = json.Marshal(text)
					}
				}
				delete(fields, "legacy")
			}
			if top["plan"], err = json.Marshal(fields); err != nil {
				return nil, err
			}
		}
	}
	return json.Marshal(top)
}

// legacyPlanSchema is the output schema of the planner as a runner without
// CapabilityAgileV1 can deliver it: its PlanResult has the key "units" and no
// subtasks, so the tasks go under "units", each one a leaf with its
// assessment. A schema that is not the plan schema is returned as it is.
func legacyPlanSchema(raw json.RawMessage) json.RawMessage {
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil {
		return raw
	}
	props, _ := schema["properties"].(map[string]any)
	tasks, ok := props["tasks"].(map[string]any)
	if !ok {
		return raw
	}
	if items, ok := tasks["items"].(map[string]any); ok {
		if p, ok := items["properties"].(map[string]any); ok {
			delete(p, "subtasks")
			if id, ok := p["id"].(map[string]any); ok {
				id["description"] = "Stable slug of the task, unique in the plan."
			}
			p["assessment"] = map[string]any{"$ref": "#/$defs/assessment"}
		}
		if req, ok := items["required"].([]any); ok {
			items["required"] = slices.DeleteFunc(req, func(k any) bool { return k == "subtasks" })
		}
	}
	tasks["description"] = "Ordered tasks that split the plan, as many as the work needs (no maximum). Each one leaves the tree building and the tests green and is delivered as one commit. You score each task; the server assigns its model, effort and budget with the selection policy."
	delete(props, "tasks")
	props["units"] = tasks
	if req, ok := schema["required"].([]any); ok {
		for i, k := range req {
			if k == "tasks" {
				req[i] = "units"
			}
		}
	}
	out, err := json.Marshal(schema)
	if err != nil {
		return raw
	}
	return out
}

// LegacyPrivateRef returns the reference refs/forge/ideas/<idea>/units/<op>
// of a refs/forge/stories/<story>/tasks/<op> reference; any other reference
// is returned as it is.
func LegacyPrivateRef(ref string) string {
	const newPrefix, oldPrefix = "refs/forge/stories/", "refs/forge/ideas/"
	rest, ok := strings.CutPrefix(ref, newPrefix)
	if !ok {
		return ref
	}
	story, op, ok := strings.Cut(rest, "/tasks/")
	if !ok {
		return ref
	}
	return oldPrefix + story + "/units/" + op
}

func renameKeys(obj map[string]json.RawMessage, table map[string]string) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(obj))
	for k, v := range obj {
		if to, ok := table[k]; ok {
			k = to
		}
		out[k] = v
	}
	return out
}

func stringField(obj map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := obj[key]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// UnmarshalJSON reads an action in either format. The task_id of the old
// envelope is the execution.
func (a *RunnerAction) UnmarshalJSON(data []byte) error {
	type plain RunnerAction
	if err := DecodeCompat(data, (*plain)(a), true); err != nil {
		return err
	}
	// step_id is the id of a step of the workflow; it is the kind only in
	// the actions that are a step of their own (the cleanup).
	if a.StepID == a.Kind {
		a.StepID = NormalizeRunnerKind(a.StepID)
	}
	a.Kind = NormalizeRunnerKind(a.Kind)
	return nil
}

func (w *Workspace) UnmarshalJSON(data []byte) error {
	type plain Workspace
	return DecodeCompat(data, (*plain)(w), false)
}

func (s *PublishTaskSpec) UnmarshalJSON(data []byte) error {
	type plain PublishTaskSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (o *PublishTaskOutput) UnmarshalJSON(data []byte) error {
	type plain PublishTaskOutput
	return DecodeCompat(data, (*plain)(o), false)
}

func (s *SyncTargetSpec) UnmarshalJSON(data []byte) error {
	type plain SyncTargetSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (o *SyncTargetOutput) UnmarshalJSON(data []byte) error {
	type plain SyncTargetOutput
	return DecodeCompat(data, (*plain)(o), false)
}

func (s *IntegrationPrepareSpec) UnmarshalJSON(data []byte) error {
	type plain IntegrationPrepareSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (o *IntegrationPrepareOutput) UnmarshalJSON(data []byte) error {
	type plain IntegrationPrepareOutput
	return DecodeCompat(data, (*plain)(o), false)
}

func (s *IntegrationPublishSpec) UnmarshalJSON(data []byte) error {
	type plain IntegrationPublishSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (o *IntegrationPublishOutput) UnmarshalJSON(data []byte) error {
	type plain IntegrationPublishOutput
	return DecodeCompat(data, (*plain)(o), false)
}

func (s *IntegrationCancelSpec) UnmarshalJSON(data []byte) error {
	type plain IntegrationCancelSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (s *ResolveConflictsSpec) UnmarshalJSON(data []byte) error {
	type plain ResolveConflictsSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (o *ResolveConflictsOutput) UnmarshalJSON(data []byte) error {
	type plain ResolveConflictsOutput
	return DecodeCompat(data, (*plain)(o), false)
}

func (s *IntegrationAdoptSpec) UnmarshalJSON(data []byte) error {
	type plain IntegrationAdoptSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (o *IntegrationAdoptOutput) UnmarshalJSON(data []byte) error {
	type plain IntegrationAdoptOutput
	return DecodeCompat(data, (*plain)(o), false)
}

// UnmarshalJSON reads the tasks of the old cleanup (the executions of the
// story) as executions.
func (s *CleanupStorySpec) UnmarshalJSON(data []byte) error {
	type plain CleanupStorySpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (c *CleanupCandidate) UnmarshalJSON(data []byte) error {
	type plain CleanupCandidate
	return DecodeCompat(data, (*plain)(c), false)
}

func (s *IntegrateSpec) UnmarshalJSON(data []byte) error {
	type plain IntegrateSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (s *ToolSpec) UnmarshalJSON(data []byte) error {
	type plain ToolSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (s *AgentSpec) UnmarshalJSON(data []byte) error {
	type plain AgentSpec
	return DecodeCompat(data, (*plain)(s), false)
}

func (o *ToolOutput) UnmarshalJSON(data []byte) error {
	type plain ToolOutput
	return DecodeCompat(data, (*plain)(o), false)
}

func (o *AgentOutput) UnmarshalJSON(data []byte) error {
	type plain AgentOutput
	return DecodeCompat(data, (*plain)(o), false)
}

func (m *FailureMetrics) UnmarshalJSON(data []byte) error {
	type plain FailureMetrics
	return DecodeCompat(data, (*plain)(m), false)
}
