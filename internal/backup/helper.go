package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// This file is what a job that changes data needs so that it can be stopped at
// any moment and leave nothing running: signals turned into a context the job
// unwinds from, and helper containers that cannot outlive the process that
// started them.

// ErrInterrupted is what a job returns after a signal asked it to stop and it
// has put things back, or finished what it could not leave half done. Test for
// it with errors.Is; the message says which of the two happened.
var ErrInterrupted = errors.New("interrupted")

// Labels on every helper container. Nothing without helperLabel is ever
// touched by the cleanup of leftovers.
const (
	helperLabel       = "homebutler.helper"
	helperFolderLabel = "homebutler.folder"
	helperPidLabel    = "homebutler.pid"
)

// helperImage is what helper containers run, as it has always been.
const helperImage = "alpine"

// stopSignals are the ones that ask a job to stop. SIGHUP is a terminal or an
// SSH session going away, which is how a long restore over SSH usually ends.
var stopSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// running counts the jobs of this process, for WaitIdle.
var running sync.WaitGroup

// stopRequested is set once a signal has interrupted a job here.
var stopRequested atomic.Bool

// WaitIdle returns once no job of this process is running. A process that is
// about to exit calls it, because the exit would otherwise cut off a job that
// is starting containers again after the same signal. The dashboard is the
// case: it gives open requests five seconds and then leaves.
func WaitIdle() { running.Wait() }

// StopRequested reports whether a signal meant for this process was taken by a
// job. A process with no signal handling of its own, such as `homebutler mcp`,
// asks after the job, since the signal no longer ends it by itself.
func StopRequested() bool { return stopRequested.Load() }

// job is one run of something that changes data.
type job struct {
	// ctx ends when a signal arrives. Work that can be abandoned uses it;
	// work that puts things back does not.
	ctx context.Context
	// what names the job on its helpers: "restore".
	what string
	// folder is the backup folder whose lock the job holds.
	folder string
	// id is in the name of everything the job creates, so two runs never
	// pick the same name and a leftover can be told from a live one.
	id      string
	helpers atomic.Int64
	end     func()
}

// startJob begins a job. The caller holds the folder's lock and calls end when
// everything has been put back or finished.
func startJob(what, folder string) *job {
	if abs, err := filepath.Abs(folder); err == nil {
		folder = abs
	}
	running.Add(1)
	ctx, cancel := context.WithCancel(context.Background())

	// A signal the process was started ignoring stays ignored: that is what
	// nohup is, and Notify would undo it.
	var catch []os.Signal
	for _, sig := range stopSignals {
		if !signal.Ignored(sig) {
			catch = append(catch, sig)
		}
	}
	ch := make(chan os.Signal, 1)
	if len(catch) > 0 {
		signal.Notify(ch, catch...)
	}
	// Writing to a terminal or pipe that has gone away would otherwise kill
	// the process with SIGPIPE halfway through putting things back.
	pipe := make(chan os.Signal, 1)
	signal.Notify(pipe, syscall.SIGPIPE)

	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
			stopRequested.Store(true)
			fmt.Fprintf(os.Stderr, "Interrupted: the %s is putting things back. Please wait.\n", what)
			cancel()
		case <-done:
		}
	}()

	var once sync.Once
	return &job{
		ctx:    ctx,
		what:   what,
		folder: folder,
		id:     strconv.Itoa(os.Getpid()) + "-" + randomHex(4),
		end: func() {
			once.Do(func() {
				close(done)
				signal.Stop(ch)
				signal.Stop(pipe)
				cancel()
				running.Done()
			})
		},
	}
}

func (j *job) interrupted() bool { return j.ctx.Err() != nil }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ownerRuns reports whether the process that made something named with a job's
// id may still be using it. An id carries its pid. This process is not
// counted: a job looks for leftovers before it creates anything itself.
func ownerRuns(id string) bool {
	pid, _, _ := strings.Cut(id, "-")
	n, err := strconv.Atoi(pid)
	return err == nil && n != os.Getpid() && util.ProcessAlive(n)
}

// execDocker is runDocker, in a variable so that a test never reaches a real
// daemon.
var execDocker = runDocker

// runDocker runs one docker command and returns its stdout.
//
// The command runs in a process group of its own. Ctrl-C goes to everything in
// the terminal's foreground group, and a `docker start` that is putting an app
// back must not die of the signal that made it necessary.
func runDocker(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	util.EnsureDockerHost()
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	ownProcessGroup(cmd)
	cmd.WaitDelay = 10 * time.Second
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = fmt.Errorf("docker %s did not finish within %s and was stopped", args[0], commandTimeout)
	case errors.Is(ctx.Err(), context.Canceled):
		err = ctx.Err()
	default:
		if line := lastLine(stderr.String()); line != "" {
			err = &commandError{line: line, cause: err}
		}
	}
	return strings.TrimSpace(stdout.String()), err
}

// commandError is a failed command, worded by its own last line of output:
// "exit status 1" on its own tells nobody that the disk is full.
type commandError struct {
	line  string
	cause error
}

func (e *commandError) Error() string { return fmt.Sprintf("%s (%v)", e.line, e.cause) }
func (e *commandError) Unwrap() error { return e.cause }

// lastLine is the last line of output that says something. docker ends an error
// with a pointer to its own help, and a failed start with the container's ID,
// and the reason is in the line before.
func lastLine(out string) string {
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "Run 'docker ") || strings.HasPrefix(line, "See 'docker ") ||
			(i > 0 && strings.HasPrefix(line, "failed to start containers:")) {
			continue
		}
		return line
	}
	return ""
}

// docker runs a command that is not given up on a signal.
func (j *job) docker(args ...string) (string, error) {
	return execDocker(context.Background(), nil, args...)
}

// helperRun is one helper container.
type helperRun struct {
	// mounts are -v values.
	mounts []string
	// script is a sh script, args its $1 and on.
	script string
	args   []string
	// stdin is what the script reads. When it is nil the script gets a stdin
	// that stays open for as long as this process lives, for helperWatchdog.
	stdin io.Reader
	// finish keeps the helper running through a signal. For the steps that
	// are over in a moment and are worse half done.
	finish bool
}

// helperWatchdog starts a script whose work must stop when homebutler is gone.
// Killing homebutler with -9, or its docker client, closes the container's
// stdin, which is the only thing that reaches it then. Without this the
// container went on writing with the lock already free for the next backup.
//
// A script that unpacks stdin needs none of this: the same end of file cuts
// its input short, and tar fails on it.
const helperWatchdog = `trap 'exit 143' TERM
exec 3<&0
(cat <&3 >/dev/null; kill -TERM 1) &
`

// helperPrefix starts the name of every helper of this job.
func (j *job) helperPrefix() string { return "homebutler-" + j.what + "-" + j.id + "-" }

// helper runs a helper container and waits for it. When the job is interrupted
// the container is removed before helper returns, so nothing is still writing
// when the caller goes on to clean up.
func (j *job) helper(h helperRun) (string, error) {
	name := j.helperPrefix() + strconv.FormatInt(j.helpers.Add(1), 10)
	args := []string{"run", "--rm", "-i", "--name", name,
		"--label", helperLabel + "=" + j.what,
		"--label", helperFolderLabel + "=" + j.folder,
		"--label", helperPidLabel + "=" + strconv.Itoa(os.Getpid()),
		"--network", "none",
	}
	for _, m := range h.mounts {
		args = append(args, "-v", m)
	}
	args = append(args, helperImage, "sh", "-c", h.script, "sh")
	args = append(args, h.args...)

	stdin := h.stdin
	if stdin == nil {
		r, w, err := os.Pipe()
		if err != nil {
			return "", err
		}
		defer r.Close()
		defer w.Close()
		stdin = r
	}

	ctx := j.ctx
	if h.finish {
		ctx = context.Background()
	}
	out, err := execDocker(ctx, stdin, args...)
	if err != nil {
		// The client is gone; the container need not be. It is stopped by the
		// daemon only, so ask the daemon.
		if rmErr := j.removeHelper(name); rmErr != nil {
			err = fmt.Errorf("%w; the helper container %s could not be removed: %v", err, name, rmErr)
		}
	}
	return out, err
}

// removeHelper removes a helper container and waits until it is gone.
func (j *job) removeHelper(name string) error {
	var err error
	for range 25 {
		if _, err = j.docker("rm", "-f", name); err == nil {
			return nil
		}
		if strings.Contains(strings.ToLower(err.Error()), "no such container") {
			return nil
		}
		// --rm is already removing it, which docker reports as an error.
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

// removeLeftoverHelpers removes the helpers of an earlier run on this folder
// that was killed. The folder's lock is held, so a helper that names the same
// folder belongs to nobody any more. The pid is checked as well, for a folder
// the lock could not be taken in.
func (j *job) removeLeftoverHelpers() error {
	out, err := j.docker("ps", "-a", "--no-trunc", "--filter", "label="+helperLabel,
		"--format", `{{.Names}}|{{.Label "`+helperPidLabel+`"}}|{{.Label "`+helperFolderLabel+`"}}`)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 3)
		if len(parts) != 3 || parts[2] != j.folder || ownerRuns(parts[1]) {
			continue
		}
		if err := j.removeHelper(parts[0]); err != nil {
			return fmt.Errorf("remove the helper container %s of an earlier run: %w", parts[0], err)
		}
	}
	return nil
}
