package util

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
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

// CmdOutput is what a command printed, by stream and as it came. The streams
// are kept apart because docker prints warnings on stderr beside the JSON or
// the IDs on stdout, and read together a warning is taken for one of them.
type CmdOutput struct {
	Stdout   string
	Stderr   string
	Combined string
}

// RunCmdContext runs a command with a deadline, until ctx is done. A command
// still running when either passes is killed and reported as not having
// finished.
//
// It is for work that holds something while it runs — a backup holds the
// backup folder's lock — where a docker call that never returns would hold
// it until the process is restarted. WaitDelay is set because killing the
// command is not enough on its own: a child it started can keep the output
// pipe open, and the wait would go on for as long as that child does.
func RunCmdContext(ctx context.Context, timeout time.Duration, name string, args ...string) (CmdOutput, error) {
	return runCmdContext(ctx, timeout, nil, false, nil, name, args)
}

// RunCmdApart is RunCmdContext for a command that puts something right, or must
// not be cut off by anything but ctx. It runs in a process group of its own:
// Ctrl-C and a closing terminal signal everything in the foreground group, and
// a `docker start` that brings an app back must not die of the signal that made
// it necessary. stdin may be nil.
func RunCmdApart(ctx context.Context, timeout time.Duration, stdin io.Reader, name string, args ...string) (CmdOutput, error) {
	return runCmdContext(ctx, timeout, stdin, true, nil, name, args)
}

// RunCmdHolding is RunCmdApart for a command that goes on when this process is
// killed, as anything in a group of its own does. It is given lock, an open file
// this process has locked, and so keeps that lock until it has ended too: the
// next run would otherwise work beside it. stdin and lock may be nil.
func RunCmdHolding(ctx context.Context, timeout time.Duration, stdin io.Reader, lock *os.File, name string, args ...string) (CmdOutput, error) {
	return runCmdContext(ctx, timeout, stdin, true, lock, name, args)
}

func runCmdContext(ctx context.Context, timeout time.Duration, stdin io.Reader, apart bool, lock *os.File, name string, args []string) (CmdOutput, error) {
	timed, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(timed, name, args...)
	if apart {
		ownProcessGroup(cmd)
	}
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock}
	}
	cmd.Stdin = stdin
	cmd.WaitDelay = 10 * time.Second
	var stdout, stderr strings.Builder
	both := &lockedBuilder{}
	cmd.Stdout = io.MultiWriter(&stdout, both)
	cmd.Stderr = io.MultiWriter(&stderr, both)
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		err = fmt.Errorf("%s %s was stopped before it finished: %w", name, firstArg(args), ctx.Err())
	case errors.Is(timed.Err(), context.DeadlineExceeded):
		err = fmt.Errorf("%s %s did not finish within %s and was stopped", name, firstArg(args), timeout)
	}
	return CmdOutput{
		Stdout:   strings.TrimSpace(stdout.String()),
		Stderr:   strings.TrimSpace(stderr.String()),
		Combined: strings.TrimSpace(both.String()),
	}, err
}

// lockedBuilder takes both streams, which are copied by a goroutine each.
type lockedBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuilder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuilder) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
