package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/util"
)

// AppLock is one job's hold on an app: an install, uninstall, purge or update of
// it, or a backup or restore of its data. It is the operating system's lock on a
// file, so a process that dies lets go of it.
type AppLock struct{ file *os.File }

// File is the locked file, for a command that has to keep the lock when this
// process is killed. It is nil when the lock could not be taken for a reason
// other than another job, such as a folder that cannot be written to.
func (l *AppLock) File() *os.File { return l.file }

// Release lets go of the app. It takes the job's name away first: the next one to
// lock the file may not be able to write, and this process may go on for days.
func (l *AppLock) Release() {
	if l.file != nil {
		_ = l.file.Truncate(0)
		filelock.Unlock(l.file)
		l.file.Close()
	}
}

// ErrAppBusy is what a job on an app returns when another one has it. Test for it
// with errors.Is.
var ErrAppBusy = errors.New("another job on this app is running")

// AppBusyError names the job that has the app, as that job wrote it.
type AppBusyError struct{ App, Holder string }

func (e *AppBusyError) Error() string {
	return fmt.Sprintf("%s is already running on %s; wait for it to finish, then try again", e.Holder, e.App)
}

func (e *AppBusyError) Is(target error) bool { return target == ErrAppBusy }

// appHolder is all that is ever written to the lock file.
var appHolder = regexp.MustCompile(`^an? [a-z]+ \(pid (\d+), since ([0-9TZ:+-]+)\)$`)

// LockApp takes an app for the job named by what, such as "an update". It does
// not wait: a second job is refused with the first one's name.
//
// The file lies beside the apps' folders, since a purge removes the app's own,
// and is never removed: a process that waits to open it would then lock another
// file of the same name. It is only for the app's user, and for root: whoever can
// open it can hold it, and keep everybody else off the app.
//
// A file that cannot be made or locked is no reason to refuse: the job could be
// done before there was a lock. The AppLock then has no File.
func LockApp(appName, what string) (*AppLock, error) {
	if err := ValidateAppName(appName); err != nil {
		return nil, err
	}
	path := filepath.Join(BaseDir(), "."+appName+".lock")
	if err := os.MkdirAll(BaseDir(), 0o755); err != nil {
		return &AppLock{}, nil
	}
	f, err := openPlain(path, os.O_RDWR|os.O_CREATE)
	if util.IsPermissionError(err) {
		f, err = openPlain(path, os.O_RDONLY) // made by a run with sudo, and enough to lock
	}
	if err != nil {
		return &AppLock{}, nil
	}
	keepToOwner(f, BaseDir())
	err = filelock.Try(f)
	if filelock.Held(err) { // for the moment AppBusy looks, perhaps
		time.Sleep(20 * time.Millisecond)
		err = filelock.Try(f)
	}
	if err != nil {
		defer f.Close()
		if !filelock.Held(err) {
			return &AppLock{}, nil
		}
		return nil, busyWith(appName, f)
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt(fmt.Appendf(nil, "%s (pid %d, since %s)", what, os.Getpid(), time.Now().Format(time.RFC3339)), 0)
	}
	return &AppLock{file: f}, nil
}

func busyWith(appName string, f *os.File) *AppBusyError {
	said, _ := io.ReadAll(io.LimitReader(f, 512))
	holder := "another homebutler job"
	if m := appHolder.FindSubmatch(said); m != nil && wrote(string(m[1]), string(m[2])) {
		holder = string(said)
	}
	return &AppBusyError{App: appName, Holder: holder}
}

// wrote reports whether the process pid can have written its name to a lock file
// at since. One that was killed leaves the name there for a job that may not write
// to the file, and its number is another process's one day.
func wrote(pid, since string) bool {
	n, err := strconv.Atoi(pid)
	if err != nil || !util.ProcessAlive(n) {
		return false
	}
	at, err := time.Parse(time.RFC3339, since)
	started := util.ProcessStart(n)
	return err == nil && (started.IsZero() || started.Before(at.Add(2*time.Second)))
}

// AppBusy returns an *AppBusyError when a job has the app, and nil otherwise. It
// takes nothing and writes nothing, for a caller that only looks.
func AppBusy(appName string) error {
	if err := ValidateAppName(appName); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(BaseDir(), "."+appName+".lock"))
	if err != nil {
		return nil // no job ever had it, or none can be asked about
	}
	defer f.Close()
	err = filelock.Try(f)
	if err == nil {
		filelock.Unlock(f)
		return nil
	}
	if !filelock.Held(err) {
		return nil
	}
	return busyWith(appName, f)
}

// lockSettled is LockApp for a job that an update which was cut off has to be
// finished before: the app's data may be the old, the new, or not there at all.
func lockSettled(appName, what string) (*AppLock, error) {
	l, err := LockApp(appName, what)
	if err != nil {
		return nil, err
	}
	if n, cut := UnfinishedUpdate(appName); cut {
		l.Release()
		if n.Unreadable() {
			return nil, unreadableNote(appName, UpdateNotePath(appName))
		}
		return nil, fmt.Errorf("an update of %s was cut off (%s). Run homebutler update %s first: that finishes or undoes it", appName, n.State, appName)
	}
	return l, nil
}

func unreadableNote(appName, path string) error {
	return fmt.Errorf("%s, which says how the last update of %s went, cannot be read. See that the app and its data are as they should be, then move that file away", path, appName)
}

// LockData takes every installed app that keeps data in one of paths, for a job
// that copies or replaces what is there. An app with an update that was cut off
// is refused, as lockSettled does. An app that another user installed counts too,
// as far as this one can open its folder, which root can.
func LockData(paths []string, what string) (release func(), err error) {
	var locks []*AppLock
	release = func() {
		for _, l := range locks {
			l.Release()
		}
	}
	for _, name := range InstalledApps() {
		dir := resolved(GetInstalledPath(name))
		if !slices.ContainsFunc(paths, func(p string) bool { return inside(dir, resolved(p)) }) {
			continue
		}
		l, err := lockSettled(name, what)
		if err != nil {
			release()
			return nil, err
		}
		locks = append(locks, l)
	}
	for _, dir := range othersApps(paths) {
		l, err := lockOthers(dir)
		if err != nil {
			release()
			return nil, err
		}
		locks = append(locks, l)
	}
	return release, nil
}

// othersApps are the folders of apps that another user installed and that keep
// data in one of paths. Only the folder tells: that user's list of apps is not
// this one's to go by.
func othersApps(paths []string) []string {
	own := resolved(BaseDir())
	var out []string
	for _, p := range paths {
		dir := appFolderIn(p)
		if dir == "" || resolved(filepath.Dir(dir)) == own || slices.Contains(out, dir) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(dir, "docker-compose.yml")); err == nil && info.Mode().IsRegular() {
			out = append(out, dir)
		}
	}
	return out
}

// appFolderIn is the part of path that is <home>/.homebutler/apps/<app>, or "".
func appFolderIn(path string) string {
	for at := filepath.Clean(path); at != filepath.Dir(at); at = filepath.Dir(at) {
		if apps := filepath.Dir(at); filepath.Base(apps) == "apps" && filepath.Base(filepath.Dir(apps)) == ".homebutler" {
			return at
		}
	}
	return ""
}

// lockOthers is lockSettled for an app in another user's home. The files are the
// ones that user's own homebutler takes, so each refuses the other. What this
// process may do there that user may not, so it follows no link, waits for no
// pipe, and writes nothing into a file.
func lockOthers(dir string) (*AppLock, error) {
	name := filepath.Base(dir)
	l := &AppLock{}
	if f, err := openLockOf(filepath.Join(filepath.Dir(dir), "."+name+".lock")); err == nil {
		err = filelock.Try(f)
		if filelock.Held(err) {
			time.Sleep(20 * time.Millisecond)
			err = filelock.Try(f)
		}
		switch {
		case err == nil:
			l.file = f
		case filelock.Held(err):
			defer f.Close()
			return nil, busyWith(name, f)
		default:
			f.Close()
		}
	}
	note := filepath.Join(dir, ".update", UpdateNoteName)
	f, err := openTheirs(note)
	if util.IsPermissionError(err) {
		return l, nil // this user cannot tell
	}
	var data []byte
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(f, 1<<20))
		f.Close()
	}
	if n, cut := unfinished(data, err); cut {
		l.Release()
		if n.Unreadable() {
			return nil, unreadableNote(name, note)
		}
		return nil, fmt.Errorf("an update of the %s in %s was cut off (%q). Run homebutler update %s first, as the user who installed it: that finishes or undoes it", name, dir, n.State, name)
	}
	return l, nil
}

func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

func inside(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// InstalledApps lists the apps installed on this machine, by name. One that is
// missing from installed.json counts when it is in its default folder, as it does
// for Installed: an update would otherwise change data that a backup does not know
// to be an app's.
func InstalledApps() []string {
	known := loadInstalled()
	var out []string
	for name := range known {
		if ValidateAppName(name) == nil {
			out = append(out, name)
		}
	}
	for name := range Registry {
		if _, listed := known[name]; !listed && Installed(name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// UpdateDir is where an update of an app keeps its note and its copies of the
// app's data.
func UpdateDir(appName string) string { return filepath.Join(GetInstalledPath(appName), ".update") }

// UpdateHelper is the name of the container that an update of an app sees to the
// app's files in, where this user may not.
func UpdateHelper(appName string) string { return updateHelper + appName }

const updateHelper = "homebutler-update-"

var measureHelper = regexp.MustCompile(`-measure-\d+$`)

// OwnContainer reports whether a container of this name is one that a job of
// homebutler runs for a moment, and so nobody's app.
func OwnContainer(name string) bool {
	if app, ok := strings.CutPrefix(name, updateHelper); ok {
		_, known := Registry[measureHelper.ReplaceAllString(app, "")]
		return known
	}
	return deliberate.OwnContainer(name)
}

// UpdateNotePath is the note.
func UpdateNotePath(appName string) string { return filepath.Join(UpdateDir(appName), UpdateNoteName) }

// UpdateNoteName is the note's name in there.
const UpdateNoteName = "state.json"

// UpdateNote is the part of the note that says how far an update is. The update
// package writes it.
type UpdateNote struct {
	State string    `json:"state"`
	Pid   int       `json:"pid"`
	At    time.Time `json:"at"`
	// Finished says that no step is left, whichever way it ended.
	Finished bool `json:"finished"`
}

// Unreadable reports whether UnfinishedUpdate could not read the note. An update
// cannot go on from it either.
func (n UpdateNote) Unreadable() bool { return n.State == "" }

// UnfinishedUpdate reads an app's note, and says whether it is of an update that
// is not finished: one that is running, or, for a caller that has the app's
// lock, one that was cut off. A note that cannot be read counts, because nothing
// then says that the app's data is whole.
func UnfinishedUpdate(appName string) (UpdateNote, bool) {
	return unfinished(os.ReadFile(UpdateNotePath(appName)))
}

func unfinished(data []byte, err error) (UpdateNote, bool) {
	if errors.Is(err, fs.ErrNotExist) {
		return UpdateNote{}, false
	}
	var n UpdateNote
	if err != nil || json.Unmarshal(data, &n) != nil || n.State == "" {
		return UpdateNote{}, true
	}
	return n, !n.Finished
}
