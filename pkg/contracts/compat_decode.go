package contracts

import "encoding/json"

// The UnmarshalJSON of the persisted types that have renamed keys or values
// (see DecodeCompat). Each decodes into a type of its own without methods, so
// that the decode does not call itself.

func (v *ExecutionView) UnmarshalJSON(data []byte) error {
	type plain ExecutionView
	if err := DecodeCompat(data, (*plain)(v), false); err != nil {
		return err
	}
	v.Lifecycle = NormalizeLifecycle(v.Lifecycle)
	return nil
}

func (p *ExecutionPause) UnmarshalJSON(data []byte) error {
	type plain ExecutionPause
	if err := DecodeCompat(data, (*plain)(p), false); err != nil {
		return err
	}
	p.Stage = NormalizeStage(p.Stage)
	return nil
}

func (f *ExecutionFlowView) UnmarshalJSON(data []byte) error {
	type plain ExecutionFlowView
	if err := DecodeCompat(data, (*plain)(f), false); err != nil {
		return err
	}
	f.Stage = NormalizeStage(f.Stage)
	return nil
}

func (s *FlowStepView) UnmarshalJSON(data []byte) error {
	type plain FlowStepView
	if err := DecodeCompat(data, (*plain)(s), false); err != nil {
		return err
	}
	s.Stage = NormalizeStage(s.Stage)
	s.Kind = NormalizeStepKind(s.Kind)
	return nil
}

func (r *ExecutionReplan) UnmarshalJSON(data []byte) error {
	type plain ExecutionReplan
	return DecodeCompat(data, (*plain)(r), false)
}

func (a *AttemptView) UnmarshalJSON(data []byte) error {
	type plain AttemptView
	return DecodeCompat(data, (*plain)(a), false)
}

func (t *ExecutionTaskView) UnmarshalJSON(data []byte) error {
	type plain ExecutionTaskView
	return DecodeCompat(data, (*plain)(t), false)
}

func (i *ExecutionStoryIntegration) UnmarshalJSON(data []byte) error {
	type plain ExecutionStoryIntegration
	return DecodeCompat(data, (*plain)(i), false)
}

func (e *CheckEvidence) UnmarshalJSON(data []byte) error {
	type plain CheckEvidence
	return DecodeCompat(data, (*plain)(e), false)
}

func (e *ExecutionEvent) UnmarshalJSON(data []byte) error {
	type plain ExecutionEvent
	return DecodeCompat(data, (*plain)(e), false)
}

func (s *ExecutionSync) UnmarshalJSON(data []byte) error {
	type plain ExecutionSync
	return DecodeCompat(data, (*plain)(s), false)
}

func (e *TaskBudgetEvent) UnmarshalJSON(data []byte) error {
	type plain TaskBudgetEvent
	return DecodeCompat(data, (*plain)(e), false)
}

func (f *ExecutionFinding) UnmarshalJSON(data []byte) error {
	type plain ExecutionFinding
	return DecodeCompat(data, (*plain)(f), false)
}

// MergeReportContent has no task id of its own: task_id is the execution in
// every document that has it.
func (c *MergeReportContent) UnmarshalJSON(data []byte) error {
	type plain MergeReportContent
	return DecodeCompat(data, (*plain)(c), true)
}

func (s *MergeReportSHAs) UnmarshalJSON(data []byte) error {
	type plain MergeReportSHAs
	return DecodeCompat(data, (*plain)(s), false)
}

func (r *PlanResult) UnmarshalJSON(data []byte) error {
	type plain PlanResult
	return DecodeCompat(data, (*plain)(r), false)
}

// CheckAttempt embeds CheckEvidence, whose UnmarshalJSON would be promoted and
// would leave out the fields of the attempt.
func (a *CheckAttempt) UnmarshalJSON(data []byte) error {
	if err := a.CheckEvidence.UnmarshalJSON(data); err != nil {
		return err
	}
	var own struct {
		Superseded  bool   `json:"superseded"`
		StaleReason string `json:"stale_reason"`
	}
	if err := json.Unmarshal(data, &own); err != nil {
		return err
	}
	a.Superseded, a.StaleReason = own.Superseded, own.StaleReason
	return nil
}
