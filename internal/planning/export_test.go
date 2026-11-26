package planning

import (
	"context"

	"dor/internal/store/db"
	"dor/pkg/contracts"
)

// CheckRunnableAll exposes the runner check of a set of models and
// enforcement capabilities to the external tests.
func (s *Service) CheckRunnableAll(ctx context.Context, base string, models, required []string) error {
	return s.checkRunnableAll(ctx, db.New(s.pool), base, models, required)
}

// CorrectionBand exposes the band that bounds a correction to the external
// tests.
var CorrectionBand = correctionBand

// TokensOfUsage exposes tokensFromUsage as (input, output, cache read, cache creation); -1 is nil.
func TokensOfUsage(usage, modelUsage []byte) [4]int64 {
	t := tokensFromUsage(usage, modelUsage)
	var out [4]int64
	for i, p := range []*int64{t.Input, t.Output, t.CacheRead, t.CacheCreation} {
		out[i] = -1
		if p != nil {
			out[i] = *p
		}
	}
	return out
}

// StepRole exposes stepRole to the external tests.
var StepRole = stepRole

// RecordCommandRun exposes recordCommandRun to the external tests.
var RecordCommandRun = recordCommandRun

// PickPauseCall exposes the choice of the call a task paused at: its id.
func PickPauseCall(calls []db.LlmCall, p *contracts.ExecutionPause) int64 {
	if c := pickPauseCall(calls, p); c != nil {
		return c.ID
	}
	return 0
}

// RecordTaskReport exposes the storing of the report of a Task to the
// external tests: as if the reporter of the execution had answered output.
func (s *Service) RecordTaskReport(ctx context.Context, view contracts.ExecutionView, task string, output []byte) error {
	q := db.New(s.pool)
	run, err := q.GetRunByExecution(ctx, view.ID)
	if err != nil {
		return err
	}
	return recordTaskReport(ctx, q, view, contracts.AttemptView{Task: task, Kind: contracts.KindTaskReport}, db.StepAttempt{RunID: run.ID}, output, s.now())
}

// ReportApplied exposes reportApplied to the external tests.
var ReportApplied = reportApplied

// ExecutionFacts exposes the facts of the call of an attempt to the external tests.
func ExecutionFacts(ex contracts.AttemptView, a db.StepAttempt, action contracts.RunnerAction) (role, phase, model, promptRef, skillRef string) {
	f := executionFacts(nil, ex, a, db.Run{Provider: "claude"}, action)
	return f.role, f.phase, f.model, f.promptRef, f.skillRef()
}
