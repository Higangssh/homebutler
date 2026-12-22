package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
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

// KeepAlive makes WaitIdle wait for the caller too, until it calls done. It is
// for whoever still has something to do when a job has returned, such as writing
// down how it ended.
func KeepAlive() (done func()) {
	running.Add(1)
	return sync.OnceFunc(running.Done)
}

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
	// work that puts things back does not. cancel ends it with a reason.
	ctx    context.Context
	cancel context.CancelCauseFunc
	// what names the job on its helpers: "backup", "restore" or "drill".
	what string
	// folder is the backup folder whose lock the job holds.
	folder string
	// service is the one a backup was asked for, if it was for one.
	service string
	// id is in the name of everything the job creates, so two runs never
	// pick the same name and a leftover can be told from a live one.
	id      string
	helpers atomic.Int64
	end     func()
	// told ends what tell began, and cannotTell is set when it could not.
	told       []func()
	cannotTell bool
	// sqlite gets a drill the program that reads databases; see startDrills.
	sqlite func() (dir string, err error)
}

// newJob is a job that ends when ctx does, for a caller that decides itself
// what a signal means. The caller holds the folder's lock, and calls cancel when
// the job is done.
func newJob(ctx context.Context, what, folder string) *job {
	if abs, err := filepath.Abs(folder); err == nil {
		folder = abs
	}
	ctx, cancel := context.WithCancelCause(ctx)
	return &job{ctx: ctx, cancel: cancel, what: what, folder: folder, id: strconv.Itoa(os.Getpid()) + "-" + randomHex(4), end: func() {}}
}

// catchSignals keeps the signals that ask this process to stop from ending it,
// until letGo is called, and calls stop on the first of them. It keeps WaitIdle
// waiting as well. The signals in ignore do nothing meanwhile.
func catchSignals(ignore []os.Signal, stop func()) (letGo func()) {
	release := KeepAlive()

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
	swallow := make(chan os.Signal, 1)
	signal.Notify(swallow, append([]os.Signal{syscall.SIGPIPE}, ignore...)...)

	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
			stopRequested.Store(true)
			stop()
		case <-done:
		}
	}()
	return sync.OnceFunc(func() {
		close(done)
		signal.Stop(ch)
		signal.Stop(swallow)
		release()
	})
}

// startJob begins a restore or a drill, which a signal stops. The caller holds
// the lock of the folder and calls end when everything has been put back or
// finished.
func startJob(what, folder string) *job {
	j := newJob(context.Background(), what, folder)
	letGo := catchSignals(nil, func() {
		fmt.Fprintf(os.Stderr, "Interrupted: the %s is putting things back. Please wait.\n", what)
		j.cancel(ErrInterrupted)
	})
	unlock := holdRestore(j.id)
	j.end = sync.OnceFunc(func() {
		unlock()
		letGo()
		j.cancel(nil)
	})
	return j
}

func (j *job) interrupted() bool { return j.ctx.Err() != nil }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ownerRuns reports whether the process that made something named with a job's
// id may still be using it. An id carries its pid. That of this process counts
// only for a restore that is running: a job looks for leftovers before it creates
// anything itself.
func ownerRuns(id string) bool {
	n := pidOf(id)
	return restoreHeld(id) || (n != os.Getpid() && util.ProcessAlive(n))
}

// pidOf is the process number in a job's id, or 0.
func pidOf(id string) int {
	pid, _, _ := strings.Cut(id, "-")
	n, err := strconv.Atoi(pid)
	if err != nil {
		return 0
	}
	return n
}

// docker runs a command that is not given up on a signal.
func (j *job) docker(args ...string) (string, error) {
	return execDocker(context.Background(), nil, args...)
}

// helperRun is one helper container.
type helperRun struct {
	// mounts are -v values, and flags anything else docker run is to get.
	mounts []string
	flags  []string
	// script is a sh script, args its $1 and on.
	script string
	args   []string
	// stdin is what the script reads. When it is nil the script gets a stdin
	// that stays open for as long as this process lives, for helperWatchdog.
	stdin io.Reader
	// finish keeps the helper running through a signal. For the steps that
	// are over in a moment and are worse half done.
	finish bool
	// network lets the script reach other machines. Only one that has none of
	// the user's data mounted gets it.
	network bool
	// limit ends the helper, when it is set, before commandTimeout would.
	limit time.Duration
}

// labels are the flags that mark what docker makes for this job.
func (j *job) labels() []string {
	return []string{
		"--label", helperLabel + "=" + j.what,
		"--label", helperFolderLabel + "=" + j.folder,
		"--label", helperPidLabel + "=" + strconv.Itoa(os.Getpid()),
	}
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
	args := append([]string{"run", "--rm", "-i", "--name", name}, j.labels()...)
	if !h.network {
		args = append(args, "--network", "none")
	}
	for _, m := range h.mounts {
		args = append(args, "-v", m)
	}
	args = append(args, h.flags...)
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
	if h.limit > 0 {
		limited, cancel := context.WithTimeout(ctx, h.limit)
		defer cancel()
		ctx = limited
	}
	out, err := execDocker(ctx, stdin, args...)
	if err != nil {
		// The client is gone; the container need not be. It is stopped by the
		// daemon only, so ask the daemon.
		if rmErr := j.removeHelper(name); rmErr != nil {
			left := fmt.Sprintf("the helper container %s could not be removed: %v", name, rmErr)
			err = fmt.Errorf("%w; %s", err, left)
			if j.interrupted() {
				// What the job then returns says that it was interrupted, and
				// not why each step ended.
				fmt.Fprintln(os.Stderr, "warning: "+left)
			}
		}
	}
	return out, err
}

// cleanupTimeout bounds each docker call that clears a helper away. They run
// when something has already gone wrong, so they must not hang on it.
const cleanupTimeout = 30 * time.Second

func cleanupDocker(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	return execDocker(ctx, nil, args...)
}

// removeHelper removes a helper container and waits until it is gone.
func (j *job) removeHelper(name string) error {
	var err error
	for range 25 {
		if _, err = cleanupDocker("rm", "-f", name); err == nil || errors.Is(err, context.DeadlineExceeded) {
			return err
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
// that was killed: those of the job named by what, or of any when it is empty.
// The folder's lock is held, so a helper that names the same folder belongs to
// nobody any more. The pid is checked as well, for a folder the lock could not
// be taken in.
func (j *job) removeLeftoverHelpers(what string) error {
	label := "label=" + helperLabel
	if what != "" {
		label += "=" + what
	}
	out, err := cleanupDocker("ps", "-a", "--no-trunc", "--filter", label,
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
