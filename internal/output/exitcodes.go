package output

import "errors"

// Canonical exit codes across standard repokeel subcommands.
// Note: `pr watch` and `keycheck` use their own outcome-coded exit tables (0-9).
const (
	ExitOK            = 0 // Clean / success
	ExitDriftOrFailed = 1 // Drift detected (--fail-on-drift) or operational failure
	ExitUsage         = 2 // Invalid flags or arguments
	ExitPolicyRefused = 6 // Refused by security policy (e.g. non-TTY/agent hooks install-global)
)

// ExitError wraps an error with a specific process exit code.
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

// WithCode creates an ExitError carrying the given exit code.
func WithCode(code int, err error) error {
	return &ExitError{Code: code, Err: err}
}

// CodeFromError extracts the exit code from an error (defaulting to ExitDriftOrFailed).
func CodeFromError(err error) int {
	if err == nil {
		return ExitOK
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	return ExitDriftOrFailed
}
