package server

import (
	"fmt"
	"maps"
	"slices"

	"dor/internal/policy"
	"dor/internal/workflowdef"
	"dor/pkg/contracts"
)

// directExecutionEfforts are the efforts a task created through the API may ask
// for: xhigh and max are only reachable as an approved exception of the
// selection policy.
var directExecutionEfforts = []string{"", "low", "medium", "high"}

// checkDirectExecution applies to a task created through the API, outside an
// approved plan, the restrictions of the units that run without the
// selection policy (those of legacy: run_as_planned): every model it names
// (of the task, of its units, of its conflict resolver and the ones its flow
// fixes) must be one of models when the server sets them, never
// claude-fable-5-1 (only an approved exception may use it), and no unit may
// ask for xhigh or max. The selection snapshot of a unit is pinned by the
// server only, from the stored selection of an approved plan: a request
// never supplies one.
func checkDirectExecution(req contracts.CreateExecutionRequest, models []string) error {
	check := func(field, m string) error {
		switch {
		case m == "" || m == workflowdef.ModelTask || m == "unit":
			return nil
		case m == policy.FableModel:
			return fmt.Errorf("%s: %s is only allowed as an approved exception of the selection policy", field, m)
		case len(models) > 0 && !slices.Contains(models, m):
			return fmt.Errorf("%s: the model %q is not allowed (one of %v)", field, m, models)
		}
		return nil
	}
	if err := check("model", req.Model); err != nil {
		return err
	}
	for i, u := range req.Tasks {
		if u.Selection != nil {
			return fmt.Errorf("tasks[%d].selection is pinned by the server from the selection policy and cannot be supplied", i)
		}
		if err := check(fmt.Sprintf("tasks[%d].model", i), u.Model); err != nil {
			return err
		}
		if !slices.Contains(directExecutionEfforts, u.Effort) {
			return fmt.Errorf("tasks[%d].effort: %q is only allowed as an approved exception of the selection policy (one of low, medium, high)", i, u.Effort)
		}
	}
	if r := req.ConflictResolver; r != nil {
		if err := check("conflict_resolver.model", r.Model); err != nil {
			return err
		}
	}
	if req.Flow != nil {
		def, err := workflowdef.Parse(req.Flow.Definition)
		if err != nil {
			return nil // the circuit refuses it with its reason
		}
		for _, s := range slices.Concat(def.Task, def.Final) {
			if s.Kind != workflowdef.KindAgent {
				continue
			}
			if err := check(fmt.Sprintf("flow step %s model", s.ID), s.Model); err != nil {
				return err
			}
			for _, c := range slices.Sorted(maps.Keys(s.ModelByComplexity)) {
				if err := check(fmt.Sprintf("flow step %s model_by_complexity.%s", s.ID, c), s.ModelByComplexity[c]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
