package workflows

import (
	"errors"
	"fmt"

	"dor/pkg/contracts"
)

var (
	ErrNotFound  = errors.New("flows: not found")
	ErrInvalid   = errors.New("flows: invalid request")
	ErrConflict  = errors.New("flows: conflict")
	ErrForbidden = errors.New("flows: forbidden")
	// ErrNotRunnable: the resolved version is not schema v3 or v4, so new
	// tasks cannot pin it. It is distinct from ErrInvalid so that callers
	// can answer 422.
	ErrNotRunnable = errors.New("flows: not runnable")
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// InvalidWorkflowError is returned when a definition does not validate. It wraps
// ErrInvalid and carries the issues so the editor can mark the nodes.
type InvalidWorkflowError struct {
	Issues []contracts.FlowIssue
}

func (e *InvalidWorkflowError) Error() string {
	return fmt.Sprintf("%v: the flow has %d problem(s)", ErrInvalid, len(e.Issues))
}

func (e *InvalidWorkflowError) Unwrap() error { return ErrInvalid }
