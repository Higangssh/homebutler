package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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
	return dockerCmdContext(context.Background(), args...)
}

// dockerCmdContext is dockerCmd for one that can be given up. A signal to this
// process does not reach it, so that Ctrl-C does not end the removal of what it
// asks to be removed.
func dockerCmdContext(ctx context.Context, args ...string) (string, error) {
	util.EnsureDockerHost()
	out, err := util.RunCmdApart(ctx, commandTimeout, nil, "docker", args...)
	return out.Combined, withReason(err, out.Stderr)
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

// lockHolder is all that is ever written to the lock file.
var lockHolder = regexp.MustCompile(`^a (backup|drill|restore) \(pid \d+, since [0-9TZ:+-]+\)$`)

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
	if err := makeFolder(dir); err != nil {
		return noop, false, nil
	}
	f, err := openPlain(filepath.Join(dir, lockFileName), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not open the backup lock in %s: %v\n", dir, err)
		return noop, false, nil
	}
	lockErr := filelock.Try(f)
	said, _ := io.ReadAll(io.LimitReader(f, 512))
	ours := lockHolder.Match(said)
	if lockErr != nil {
		f.Close()
		// Whoever can write to the folder can write this file.
		name := "another backup, drill or restore"
		if ours {
			name = string(said)
		}
		return nil, false, &BusyError{Holder: name}
	}
	// Who holds it, for the job that is refused. Written after the lock is
	// taken, so it names the holder and not a job that gave up. A file that
	// says anything else is somebody's, under this name through a hard link.
	if ours || len(said) == 0 {
		if err := f.Truncate(0); err == nil {
			if _, err := f.Seek(0, io.SeekStart); err == nil {
				fmt.Fprintf(f, "%s (pid %d, since %s)", what, os.Getpid(), time.Now().Format(time.RFC3339))
			}
		}
	}
	return func() {
		filelock.Unlock(f)
		f.Close()
	}, true, nil
}

// makeFolder is os.MkdirAll. As root it also gives the folder of a project, in a
// backup folder that is there, to that one's owner: after one backup with sudo,
// they could otherwise put no backup of their own beside it.
//
// They can move things in there meanwhile, and Mkdir does not say what it made. So
// the owner is changed on the open folder, and only of an empty one that is root's:
// by its name, it could be a file of the system by then.
func makeFolder(dir string) error {
	backups := filepath.Dir(filepath.Dir(dir))
	if info, err := os.Stat(backups); os.Geteuid() == 0 && err == nil && filepath.Base(filepath.Dir(dir)) == projectsFolder {
		if uid, ok := ownerOf(info); ok && uid != 0 {
			at, err := os.OpenRoot(backups)
			if err != nil {
				return err
			}
			for _, name := range []string{projectsFolder, filepath.Base(dir)} {
				made := at.Mkdir(name, 0o755) == nil
				next, err := at.OpenRoot(name)
				at.Close()
				if err != nil {
					// A link to another disk, which a Root does not follow.
					return os.MkdirAll(dir, 0o755)
				}
				if at = next; made {
					giveEmpty(at, uid)
				}
			}
			return at.Close()
		}
	}
	return os.MkdirAll(dir, 0o755)
}

func giveEmpty(folder *os.Root, uid int) {
	f, err := folder.Open(".")
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return
	}
	if owner, ok := ownerOf(info); !ok || owner != 0 {
		return
	}
	if _, err := f.Readdirnames(1); errors.Is(err, io.EOF) {
		_ = f.Chown(uid, -1)
	}
}

// restoreLocks is where a running restore has its lock file. Every homebutler on
// this machine has to look in the same place, so it is not os.TempDir, which is
// another folder for another user on a Mac, and wherever TMPDIR says.
var restoreLocks = func() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	return "/tmp"
}()

func restoreLock(id string) string { return filepath.Join(restoreLocks, tempPrefix+id+".lock") }

// holdRestore makes and locks the file that says this restore is running. The
// folder it leaves in the data has a process number in its name, and that number
// says too little: a process that lives on, such as `homebutler mcp`, can have
// failed to remove the folder, and the number of one that is gone is given out
// again. The lock goes with the job, or with the process.
//
// Without the file, because it could not be made or is in another container's
// /tmp, the restore counts as ended. Another one then stops at the helper
// containers it sees, or fails on what it finds changed; see ranAgain.
func holdRestore(id string) (release func()) {
	f, err := os.OpenFile(restoreLock(id), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return func() {}
	}
	_ = f.Chmod(0o644) // whatever the umask: another user's backup asks too
	_ = filelock.Try(f)
	return func() {
		filelock.Unlock(f)
		f.Close()
		_ = os.Remove(f.Name())
	}
}

func restoreHeld(id string) bool {
	f, err := openPlain(restoreLock(id), os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := filelock.Try(f); err != nil {
		return filelock.Held(err)
	}
	filelock.Unlock(f)
	return false
}
