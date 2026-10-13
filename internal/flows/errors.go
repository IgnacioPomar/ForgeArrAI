package flows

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
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// InvalidFlowError is returned when a definition does not validate. It wraps
// ErrInvalid and carries the issues so the editor can mark the nodes.
type InvalidFlowError struct {
	Issues []contracts.FlowIssue
}

func (e *InvalidFlowError) Error() string {
	return fmt.Sprintf("%v: the flow has %d problem(s)", ErrInvalid, len(e.Issues))
}

func (e *InvalidFlowError) Unwrap() error { return ErrInvalid }
