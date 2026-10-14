package feature_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"dor/internal/feature"
	"dor/internal/workflow"
)

func ptr(v int) *int { return &v }

func TestTransition(t *testing.T) {
	t.Skip("pendiente: el paquete feature es un esqueleto sin implementar (se aborda en otra historia)")
	const (
		pending = workflow.StepPending
		ready   = workflow.StepReady
		running = workflow.StepRunning
		done    = workflow.StepDone
		skipped = workflow.StepSkipped
		failed  = workflow.StepFailed
	)
	allowed := [][2]workflow.StepStatus{
		{pending, ready},
		{pending, skipped},
		{ready, running},
		{running, done},
		{running, failed},
		{running, ready},
		{failed, ready},
	}
	forbidden := [][2]workflow.StepStatus{
		{pending, running},
		{pending, done},
		{ready, done},
		{ready, skipped},
		{failed, done},
		{done, running},
		{done, ready},
		{done, failed},
		{skipped, ready},
		{skipped, done},
		{running, running},
		{done, done},
	}
	for _, tr := range allowed {
		assert.NoError(t, feature.Transition(tr[0], tr[1]), "%s→%s", tr[0], tr[1])
	}
	for _, tr := range forbidden {
		assert.ErrorIs(t, feature.Transition(tr[0], tr[1]), feature.ErrInvalidTransition, "%s→%s", tr[0], tr[1])
	}
}

func TestCanApprove(t *testing.T) {
	t.Skip("pendiente: el paquete feature es un esqueleto sin implementar (se aborda en otra historia)")
	resolved := []feature.Finding{{ID: "F1", Resolution: feature.FindingResolved}, {ID: "F2", Resolution: feature.FindingAccepted}}
	open := []feature.Finding{{ID: "F1", Resolution: feature.FindingResolved}, {ID: "F2"}}

	cases := []struct {
		name    string
		version int
		reviews []feature.Review
		want    error
	}{
		{"reviewed version without findings", 1, []feature.Review{{ReviewedVersion: 1}}, nil},
		{"revision that resolved the review", 2, []feature.Review{{ReviewedVersion: 1, ResolvedInto: ptr(2), Findings: resolved}}, nil},
		{"no review at all", 1, nil, feature.ErrNoReview},
		{"review of an older draft", 3, []feature.Review{{ReviewedVersion: 1, ResolvedInto: ptr(2), Findings: resolved}}, feature.ErrNoReview},
		{"findings still open", 2, []feature.Review{{ReviewedVersion: 1, ResolvedInto: ptr(2), Findings: open}}, feature.ErrFindingsOpen},
		{"picks the review of that version", 3, []feature.Review{
			{ReviewedVersion: 1, ResolvedInto: ptr(2), Findings: open},
			{ReviewedVersion: 3, Findings: resolved},
		}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := feature.CanApprove(tc.version, tc.reviews)
			if tc.want == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

func TestIsApprovedTargetsExactVersion(t *testing.T) {
	t.Skip("pendiente: el paquete feature es un esqueleto sin implementar (se aborda en otra historia)")
	decisions := []feature.Decision{
		{ArtifactKind: "pbi", Version: 1, Verdict: feature.VerdictApprove},
		{ArtifactKind: "plan", Version: 2, Verdict: feature.VerdictApprove},
		{ArtifactKind: "pbi", Version: 3, Verdict: feature.VerdictApprove},
		{ArtifactKind: "pbi", Version: 3, Verdict: feature.VerdictReject},
	}
	assert.True(t, feature.IsApproved(decisions, "pbi", 1))
	assert.False(t, feature.IsApproved(decisions, "pbi", 2), "approval of v1 does not approve v2")
	assert.False(t, feature.IsApproved(decisions, "pbi", 3), "a later rejection wins")
	assert.True(t, feature.IsApproved(decisions, "plan", 2))
	assert.False(t, feature.IsApproved(nil, "pbi", 1))
}

func TestTestStatusFor(t *testing.T) {
	t.Skip("pendiente: el paquete feature es un esqueleto sin implementar (se aborda en otra historia)")
	cases := []struct {
		name    string
		results []feature.TestResult
		commit  string
		want    feature.TestStatus
	}{
		{"no results", nil, "c1", feature.TestUnknown},
		{"green on current commit", []feature.TestResult{{Commit: "c1", Green: true}}, "c1", feature.TestGreen},
		{"red then fixed on same commit", []feature.TestResult{{Commit: "c1"}, {Commit: "c1", Green: true}}, "c1", feature.TestGreen},
		{"red after correction commit", []feature.TestResult{{Commit: "c1"}, {Commit: "c2"}}, "c2", feature.TestRed},
		{"new commit invalidates previous green", []feature.TestResult{{Commit: "c1", Green: true}}, "c2", feature.TestStale},
		{"fail then fix on new commit", []feature.TestResult{{Commit: "c1"}, {Commit: "c2", Green: true}}, "c2", feature.TestGreen},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, feature.TestStatusFor(tc.results, tc.commit))
		})
	}
}

func closable() feature.Snapshot {
	return feature.Snapshot{
		Steps: []feature.StepSnapshot{
			{Key: "implement", Required: true, Status: workflow.StepDone},
			{Key: "answer", Required: true, Status: workflow.StepSkipped},
			{Key: "optional-lint", Required: false, Status: workflow.StepFailed},
		},
		Reviews:            []feature.Review{{ReviewedVersion: 1, ResolvedInto: ptr(2), Findings: []feature.Finding{{ID: "F1", Resolution: feature.FindingAccepted}}}},
		ApprovedPBIVersion: ptr(2),
		TestStatus:         feature.TestGreen,
	}
}

func TestCanCloseWhenEverythingIsSatisfied(t *testing.T) {
	t.Skip("pendiente: el paquete feature es un esqueleto sin implementar (se aborda en otra historia)")
	ok, blockers := feature.CanClose(closable())
	assert.True(t, ok)
	assert.Empty(t, blockers)
}

func TestCanCloseReportsBlockers(t *testing.T) {
	t.Skip("pendiente: el paquete feature es un esqueleto sin implementar (se aborda en otra historia)")
	cases := []struct {
		name   string
		mutate func(*feature.Snapshot)
		want   feature.Blocker
	}{
		{"required step open", func(s *feature.Snapshot) { s.Steps[0].Status = workflow.StepRunning }, feature.Blocker{Code: feature.BlockerStepOpen, Ref: "implement"}},
		{"open question", func(s *feature.Snapshot) { s.OpenQuestions = 1 }, feature.Blocker{Code: feature.BlockerOpenQuestions}},
		{"finding unresolved", func(s *feature.Snapshot) { s.Reviews[0].Findings[0].Resolution = feature.FindingOpen }, feature.Blocker{Code: feature.BlockerFindingOpen, Ref: "F1"}},
		{"pbi not approved", func(s *feature.Snapshot) { s.ApprovedPBIVersion = nil }, feature.Blocker{Code: feature.BlockerPBINotApproved}},
		{"tests stale", func(s *feature.Snapshot) { s.TestStatus = feature.TestStale }, feature.Blocker{Code: feature.BlockerTestsNotGreen}},
		{"tests red", func(s *feature.Snapshot) { s.TestStatus = feature.TestRed }, feature.Blocker{Code: feature.BlockerTestsNotGreen}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := closable()
			tc.mutate(&s)
			ok, blockers := feature.CanClose(s)
			assert.False(t, ok)
			assert.Equal(t, []feature.Blocker{tc.want}, blockers)
		})
	}
}

func TestCanCloseReportsEveryBlocker(t *testing.T) {
	t.Skip("pendiente: el paquete feature es un esqueleto sin implementar (se aborda en otra historia)")
	s := closable()
	s.OpenQuestions = 2
	s.ApprovedPBIVersion = nil
	s.TestStatus = feature.TestUnknown
	ok, blockers := feature.CanClose(s)
	assert.False(t, ok)
	assert.ElementsMatch(t, []feature.Blocker{
		{Code: feature.BlockerOpenQuestions},
		{Code: feature.BlockerPBINotApproved},
		{Code: feature.BlockerTestsNotGreen},
	}, blockers)
}
