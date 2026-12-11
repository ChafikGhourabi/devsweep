package cli

import (
	"context"
	"errors"
)

// ExitError carries a process exit code. Err may be nil: the command already
// printed everything (exit 2 after a summary).
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// exitCode maps a command error to the process exit code: the code of an
// ExitError, 130 when the run was cancelled (Ctrl-C), 1 for any other error.
func exitCode(err error) int {
	var ee *ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.Code
	case errors.Is(err, context.Canceled):
		return 130
	}
	return 1
}
