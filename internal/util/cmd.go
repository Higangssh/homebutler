package util

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// RunCmd executes a command and returns trimmed stdout.
// It does NOT pass through a shell — arguments are explicit.
// This prevents command injection attacks.
func RunCmd(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// RunCmdTimeout is RunCmd with a deadline. A command still running when it
// passes is killed and reported as not having finished.
//
// It is for work that holds something while it runs — a backup holds the
// backup folder's lock — where a docker call that never returns would hold
// it until the process is restarted. WaitDelay is set because killing the
// command is not enough on its own: a child it started can keep the output
// pipe open, and the wait would go on for as long as that child does.
func RunCmdTimeout(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("%s %s did not finish within %s and was stopped", name, firstArg(args), timeout)
	}
	return strings.TrimSpace(string(out)), err
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
