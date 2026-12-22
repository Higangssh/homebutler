package backup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/util"
)

// commandTimeout bounds each external command a backup, drill or restore
// runs: docker, and tar. It is generous because copying a large volume is one
// command, and it exists for the command that never returns — a hung docker
// daemon — which would otherwise hold the folder's lock until the process was
// restarted. It bounds each command, not the whole job: a drill of ten apps
// runs ten of them.
var commandTimeout = 2 * time.Hour

func dockerCmd(args ...string) (string, error) {
	util.EnsureDockerHost()
	return runCmd("docker", args...)
}

// ErrBusy is what a backup, drill or restore returns when another one holds
// the backup folder. Test for it with errors.Is; the error itself is a
// *BusyError naming the job that holds it.
var ErrBusy = errors.New("another backup, drill or restore is running")

// BusyError names the job that holds the lock, as that job wrote it.
type BusyError struct{ Holder string }

func (e *BusyError) Error() string {
	return fmt.Sprintf("%s is already running in this backup folder; wait for it to finish, then try again", e.Holder)
}

func (e *BusyError) Is(target error) bool { return target == ErrBusy }

// lockFileName sits beside the archives. It is never removed: removing it
// while another process waits to open it would let two of them lock two
// different files of the same name.
const lockFileName = ".homebutler.lock"

// lockFolder takes the backup folder for one backup, drill or restore, across
// every process that might run one: the CLI, cron, `homebutler mcp` and the
// dashboard. Two at once read volumes while another writes them, and a
// backup taken during a restore archives half of each.
//
// The lock is the operating system's (flock, or LockFileEx on Windows), so a
// process that dies lets go of it without anyone cleaning up. It does not
// wait: the second job is refused at once with the first one's name, rather
// than queued to run minutes later after whoever asked has stopped watching.
//
// A folder the lock file cannot be created in — read-only, or not there —
// is not a reason to refuse the job. That folder was usable without a lock
// before there was one, and the restore that most needs to run may be from a
// read-only copy.
func lockFolder(dir, what string) (release func(), err error) {
	release, _, err = holdFolder(dir, what)
	return release, err
}

// holdFolder is lockFolder, saying whether the lock was really taken. Clearing
// up after a killed job is only safe when it was: without it, what looks left
// behind may be another job's, still running.
func holdFolder(dir, what string) (release func(), held bool, err error) {
	noop := func() {}
	if dir == "" {
		return noop, false, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return noop, false, nil
	}
	f, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not open the backup lock in %s: %v\n", dir, err)
		return noop, false, nil
	}
	if err := filelock.Try(f); err != nil {
		holder, _ := io.ReadAll(io.LimitReader(f, 512))
		f.Close()
		name := strings.TrimSpace(string(holder))
		if name == "" {
			name = "another backup, drill or restore"
		}
		return nil, false, &BusyError{Holder: name}
	}
	// Who holds it, for the job that is refused. Written after the lock is
	// taken, so it names the holder and not a job that gave up.
	if err := f.Truncate(0); err == nil {
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			fmt.Fprintf(f, "%s (pid %d, since %s)", what, os.Getpid(), time.Now().Format(time.RFC3339))
		}
	}
	return func() {
		filelock.Unlock(f)
		f.Close()
	}, true, nil
}
