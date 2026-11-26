package workflowdef

import (
	"encoding/json"

	"dor/pkg/contracts"
)

// legacyDefinition rewrites a definition of schema 1 to 4 to the names of
// schema 5, so that the published versions, which are immutable and keep the
// vocabulary they were written with, are read as they were meant:
//   - the stage "unit" is "task";
//   - the steps publish_unit and finalize_idea are publish_task and
//     finalize_story, and so are the gates of the same name;
//   - the session and the model "unit" are "task".
//
// A definition that is not an object with a schema_version of 1 to 4, or that
// cannot be rewritten, is returned as it is for the strict decoder to
// report. Schema 5 is never rewritten: it must use the new names.
func legacyDefinition(data []byte) []byte {
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return data
	}
	var version int
	if json.Unmarshal(doc["schema_version"], &version) != nil || version < SchemaVersionPhases || version >= SchemaVersion {
		return data
	}
	if raw, ok := doc["unit"]; ok {
		delete(doc, "unit")
		if _, exists := doc["task"]; !exists {
			doc["task"] = raw
		}
	}
	for _, key := range []string{"steps", "task", "final"} {
		if raw, ok := doc[key]; ok {
			if out, ok := legacySteps(raw); ok {
				doc[key] = out
			}
		}
	}
	if raw, ok := doc["gates"]; ok {
		var gates map[string]json.RawMessage
		if json.Unmarshal(raw, &gates) == nil {
			renameKey(gates, "publish_unit", GatePublishTask)
			renameKey(gates, "finalize_idea", GateFinalizeStory)
			if out, err := json.Marshal(gates); err == nil {
				doc["gates"] = out
			}
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return data
	}
	return out
}

func renameKey(m map[string]json.RawMessage, old, cur string) {
	if raw, ok := m[old]; ok {
		delete(m, old)
		if _, exists := m[cur]; !exists {
			m[cur] = raw
		}
	}
}

// legacySteps rewrites the kinds and the "unit" values of a list of steps.
func legacySteps(raw json.RawMessage) (json.RawMessage, bool) {
	var steps []map[string]json.RawMessage
	if json.Unmarshal(raw, &steps) != nil {
		return nil, false
	}
	for _, s := range steps {
		legacyString(s, "kind", contracts.NormalizeStepKind)
		legacyString(s, "session", unitToTask)
		legacyString(s, "model", unitToTask)
		if byComplexity, ok := s["model_by_complexity"]; ok {
			var models map[string]string
			if json.Unmarshal(byComplexity, &models) == nil {
				for k, m := range models {
					models[k] = unitToTask(m)
				}
				if out, err := json.Marshal(models); err == nil {
					s["model_by_complexity"] = out
				}
			}
		}
	}
	out, err := json.Marshal(steps)
	return out, err == nil
}

func unitToTask(s string) string {
	if s == "unit" {
		return "task"
	}
	return s
}

func legacyString(m map[string]json.RawMessage, key string, f func(string) string) {
	var s string
	if raw, ok := m[key]; ok && json.Unmarshal(raw, &s) == nil {
		if out, err := json.Marshal(f(s)); err == nil {
			m[key] = out
		}
	}
}
