// Package feature holds the deterministic rules of a feature's lifecycle:
// step transitions, PBI approval, test status per commit and closing.
package feature

import (
	"errors"

	"dor/internal/workflow"
)

var (
	ErrNotImplemented    = errors.New("feature: not implemented")
	ErrInvalidTransition = errors.New("feature: invalid step transition")
	ErrNoReview          = errors.New("feature: PBI version has no adversarial review")
	ErrFindingsOpen      = errors.New("feature: review findings are not resolved or accepted")
	ErrNotFound          = errors.New("feature: not found")
	ErrVersionConflict   = errors.New("feature: version does not match If-Match")
)

// Transition validates a phase_steps status change. Allowed:
// PENDING→READY, PENDING→SKIPPED, READY→RUNNING, RUNNING→DONE,
// RUNNING→FAILED, RUNNING→READY (lease lost) and FAILED→READY (retry).
func Transition(from, to workflow.StepStatus) error {
	return ErrNotImplemented
}

type FindingResolution string

const (
	FindingOpen     FindingResolution = ""
	FindingResolved FindingResolution = "resolved"
	FindingAccepted FindingResolution = "accepted" // expressly accepted by the user
)

type Finding struct {
	ID         string
	Resolution FindingResolution
}

// Review is an adversarial review of one exact PBI version. When its findings
// are resolved by a new revision, ResolvedInto is that revision's version.
type Review struct {
	ReviewedVersion int
	ResolvedInto    *int
	Findings        []Finding
}

// CanApprove reports whether pbiVersion may be approved: a review must target
// that exact version (directly or through ResolvedInto) and all of its
// findings must be resolved or accepted. A review of an older draft does not
// enable approving a later one.
func CanApprove(pbiVersion int, reviews []Review) error {
	return ErrNotImplemented
}

type Verdict string

const (
	VerdictApprove Verdict = "approve"
	VerdictReject  Verdict = "reject"
)

// Decision is a human decision on an exact artifact version, in the order
// recorded in events.
type Decision struct {
	ArtifactKind string
	Version      int
	Verdict      Verdict
}

// IsApproved reports whether the latest decision on that exact version of the
// artifact is an approval.
func IsApproved(decisions []Decision, kind string, version int) bool {
	return false
}

type TestStatus string

const (
	TestUnknown TestStatus = "unknown"
	TestGreen   TestStatus = "green"
	TestRed     TestStatus = "red"
	TestStale   TestStatus = "stale" // results exist, but not for the current commit
)

// TestResult is one tool execution result, in execution order.
type TestResult struct {
	Commit string
	Green  bool
}

// TestStatusFor returns latest_test_status for currentCommit. A later commit
// invalidates an earlier green result.
func TestStatusFor(results []TestResult, currentCommit string) TestStatus {
	return ""
}

type StepSnapshot struct {
	Key      string
	Required bool
	Status   workflow.StepStatus
}

type Snapshot struct {
	Steps              []StepSnapshot
	OpenQuestions      int
	Reviews            []Review
	ApprovedPBIVersion *int
	TestStatus         TestStatus
}

type BlockerCode string

const (
	BlockerStepOpen       BlockerCode = "required_step_open"
	BlockerOpenQuestions  BlockerCode = "open_questions"
	BlockerFindingOpen    BlockerCode = "finding_unresolved"
	BlockerPBINotApproved BlockerCode = "pbi_not_approved"
	BlockerTestsNotGreen  BlockerCode = "tests_not_green"
)

type Blocker struct {
	Code BlockerCode
	Ref  string // step key or finding id, when applicable
}

// CanClose reports whether the feature can be closed and, if not, every
// blocker. Required steps must be DONE or SKIPPED.
func CanClose(s Snapshot) (bool, []Blocker) {
	return false, nil
}
