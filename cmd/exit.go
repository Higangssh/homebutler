package cmd

import "errors"

// ExitError is a command's failure with the exit status it leaves with. Every
// other error is status 1.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }

func (e *ExitError) Unwrap() error { return e.Err }

// ExitCode is the status to end the process with after Execute returned err. It
// asks for this type and not for any ExitCode method: a command that ran docker
// has docker's status in its error, which is not homebutler's.
func ExitCode(err error) int {
	var e *ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &e):
		return e.Code
	}
	return 1
}
