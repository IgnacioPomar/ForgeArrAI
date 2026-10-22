package policy

import (
	"context"
	"sort"
	"strconv"

	"dor/pkg/contracts"
)

// calibrationLegacy is the key of the units that ran outside the policy.
const calibrationLegacy = "legacy"

// Calibrate aggregates the units of the task views by band, risk level,
// model, effort and policy version. Units without a pinned selection, and
// legacy ones, fall under the key "legacy".
func Calibrate(views []contracts.ExecutionView) contracts.CalibrationReport {
	type acc struct {
		g        contracts.CalibrationGroup
		ms       int64
		limited  float64
		limitedS float64
	}
	dims := make([]map[string]*acc, 5)
	for i := range dims {
		dims[i] = map[string]*acc{}
	}
	rep := contracts.CalibrationReport{Executions: len(views)}
	for _, v := range views {
		for _, u := range v.Tasks {
			rep.Tasks++
			s := u.Selection
			legacy := s == nil || s.Legacy
			keys := [5]string{calibrationLegacy, calibrationLegacy, calibrationLegacy, calibrationLegacy, calibrationLegacy}
			if legacy {
				rep.LegacyTasks++
				if u.Model != "" {
					keys[2] = u.Model
				}
				if u.Effort != "" {
					keys[3] = u.Effort
				}
			} else {
				if s.Band != nil {
					keys[0] = strconv.Itoa(s.Band.Min) + "-" + strconv.Itoa(s.Band.Max)
				} else {
					keys[0] = "exception"
				}
				if s.Risk.Level != "" {
					keys[1] = s.Risk.Level
				}
				keys[2], keys[3] = s.Model, s.Effort
				keys[4] = strconv.Itoa(s.PolicyVersion)
			}
			for i, k := range keys {
				if k == "" {
					k = "unknown"
				}
				a := dims[i][k]
				if a == nil {
					a = &acc{g: contracts.CalibrationGroup{Key: k}}
					dims[i][k] = a
				}
				a.g.Tasks++
				switch u.Status {
				case contracts.TaskDone:
					a.g.Done++
				case contracts.TaskFailed:
					a.g.Failed++
				}
				a.g.Corrections += u.Round
				if b := u.Budget; b != nil {
					a.g.SpentUSD += b.SpentUSD
					if b.SpentUSD > a.g.MaxSpentUSD {
						a.g.MaxSpentUSD = b.SpentUSD
					}
					a.ms += b.ElapsedMS
					a.g.Violations += b.Violations
					if b.Exhausted {
						a.g.Exhausted++
					}
					if b.LimitUSD > 0 {
						a.g.LimitUSD += b.LimitUSD
						a.limitedS += b.SpentUSD
					}
				}
			}
		}
	}
	out := func(m map[string]*acc) []contracts.CalibrationGroup {
		gs := make([]contracts.CalibrationGroup, 0, len(m))
		for _, a := range m {
			g := a.g
			g.AvgSpentUSD = g.SpentUSD / float64(g.Tasks)
			g.AvgMinutes = float64(a.ms) / float64(g.Tasks) / 60000
			if g.LimitUSD > 0 {
				g.Utilization = a.limitedS / g.LimitUSD
			}
			gs = append(gs, g)
		}
		sort.Slice(gs, func(i, j int) bool { return gs[i].Key < gs[j].Key })
		return gs
	}
	rep.ByBand, rep.ByRisk, rep.ByModel, rep.ByEffort, rep.ByPolicy = out(dims[0]), out(dims[1]), out(dims[2]), out(dims[3]), out(dims[4])
	return rep
}

// CalibrationService builds the calibration report from the stored tasks.
type CalibrationService struct {
	// Views returns the view of every task.
	Views func(ctx context.Context, f contracts.CalibrationFilter) ([]contracts.ExecutionView, error)
}

func (s CalibrationService) Calibration(ctx context.Context, f contracts.CalibrationFilter) (contracts.CalibrationReport, error) {
	views, err := s.Views(ctx, f)
	if err != nil {
		return contracts.CalibrationReport{}, err
	}
	return Calibrate(views), nil
}
