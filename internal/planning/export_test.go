package planning

import (
	"context"

	"dor/internal/store/db"
)

// CheckRunnableAll exposes the runner check of a set of models and
// enforcement capabilities to the external tests.
func (s *Service) CheckRunnableAll(ctx context.Context, base string, models, required []string) error {
	return s.checkRunnableAll(ctx, db.New(s.pool), base, models, required)
}

// CorrectionBand exposes the band that bounds a correction to the external
// tests.
var CorrectionBand = correctionBand
