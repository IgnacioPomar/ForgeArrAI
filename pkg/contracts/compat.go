package contracts

import (
	"bytes"
	"encoding/json"
)

// Persisted documents (the req, view and attempts of an execution, the
// content of a merge report, the result of a planner round) outlive the names
// of the code: they are written with the agile vocabulary (story, task) and
// read with both. Every type that is stored as JSON and has a key that was
// renamed decodes through DecodeCompat from its UnmarshalJSON.

// legacyKeys maps the key an old document used to the one it has now. It is
// applied to the keys of one object at a time, never to nested ones: each
// nested type that has renamed keys has its own UnmarshalJSON.
var legacyKeys = map[string]string{
	"idea_id":            "story_id",
	"idea_branch":        "story_branch",
	"idea_branch_id":     "story_branch_id",
	"idea_expected_base": "story_expected_base",
	"idea_base":          "story_base",
	"idea_base_sha":      "story_base_sha",
	"idea_tip":           "story_tip",
	"idea_tip_before":    "story_tip_before",
	"idea_tip_after":     "story_tip_after",
	"idea_tip_sha":       "story_tip_sha",
	"idea_tip_tree":      "story_tip_tree",
	"idea_tree":          "story_tree",
	"idea_integration":   "story_integration",
	"units":              "tasks",
	"unit":               "task",
	"unit_id":            "task_id",
	"unit_branch":        "task_branch",
	"unit_base":          "task_base",
	"current_unit":       "current_task",
	"final_unit":         "final_task",
	"from_unit":          "from_task",
	"pending_unit":       "pending_task",
	"completed_units":    "completed_tasks",
	"previous_units":     "previous_tasks",
	"unit_branches":      "task_branches",
	"publish_unit":       "publish_task",
	"cleanup_idea":       "cleanup_story",
}

// legacyExecutionKeys are the keys of the documents of the old vocabulary in
// which the execution of a story was called a task. They collide with the new
// names of the units (task, tasks, task_id), so they only apply to a
// document that has some other legacy key, or to a type that has no task of
// its own (see DecodeCompat).
var legacyExecutionKeys = map[string]string{
	"task_id":    "execution_id",
	"tasks":      "executions",
	"executions": "attempts",
}

// DecodeCompat decodes data into v (a pointer to a type without the
// UnmarshalJSON that calls it) after moving the legacy keys of the top-level
// object to their current name. A key whose current name is also present is
// dropped: the new document wins. executionKeys says the type has no tasks
// of its own, so the legacy execution keys apply to every document of it.
func DecodeCompat(data []byte, v any, executionKeys bool) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return json.Unmarshal(data, v)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return err
	}
	legacy := executionKeys
	for k := range obj {
		if _, ok := legacyKeys[k]; ok {
			legacy = true
			break
		}
	}
	if !legacy {
		return json.Unmarshal(data, v)
	}
	// The execution keys go first: their new names are the old names of the
	// unit keys.
	for _, aliases := range []map[string]string{legacyExecutionKeys, legacyKeys} {
		moved := map[string]json.RawMessage{}
		for old, cur := range aliases {
			if raw, ok := obj[old]; ok {
				delete(obj, old)
				moved[cur] = raw
			}
		}
		for cur, raw := range moved {
			if _, exists := obj[cur]; !exists {
				obj[cur] = raw
			}
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, v)
}

// Names of what persisted documents record as a value, with the ones they
// had before. They are read with both and written with the current one.
const (
	// StageTask is the stage of a workflow that repeats for every task;
	// the old documents call it "unit".
	StageTask       = "task"
	StageTaskLegacy = "unit"
	// StepKindPublishTask and StepKindFinalizeStory are the workflow steps
	// that close the task and the final stage (workflowdef.KindPublishTask
	// and KindFinalizeStory); old documents have publish_unit and
	// finalize_idea.
	StepKindPublishTask   = "publish_task"
	StepKindFinalizeStory = "finalize_story"
	// LifecycleStoryBranchV1Legacy is how old documents name
	// LifecycleStoryBranchV1.
	LifecycleStoryBranchV1Legacy = "idea_branch_v1"
)

// NormalizeStage returns the current name of a stage ("unit" is "task").
func NormalizeStage(s string) string {
	if s == StageTaskLegacy {
		return StageTask
	}
	return s
}

// NormalizeStepKind returns the current name of a workflow step kind.
func NormalizeStepKind(k string) string {
	switch k {
	case "publish_unit":
		return StepKindPublishTask
	case "finalize_idea":
		return StepKindFinalizeStory
	}
	return k
}

// NormalizeLifecycle returns the current name of a lifecycle.
func NormalizeLifecycle(l string) string {
	if l == LifecycleStoryBranchV1Legacy {
		return LifecycleStoryBranchV1
	}
	return l
}

// DecodeStoredRequest reads the request of an execution as it was stored,
// with the names it had when it was written. The request has no UnmarshalJSON
// of its own on purpose: it is also the body of the HTTP request that creates
// an execution, which accepts the current names only and rejects what it does
// not know.
func DecodeStoredRequest(data []byte, r *CreateExecutionRequest) error {
	if err := DecodeCompat(data, r, false); err != nil {
		return err
	}
	r.Lifecycle = NormalizeLifecycle(r.Lifecycle)
	return nil
}
