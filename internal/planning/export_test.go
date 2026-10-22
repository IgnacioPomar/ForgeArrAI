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
