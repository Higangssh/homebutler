package server

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/service"
)

// watchStarted asks the supervisor about the watch service. A variable so
// tests can answer for systemd and launchd on any machine.
var watchStarted = func() (installed bool, unit string, st service.State) {
	installed, unit = service.InstalledUnit(service.Watch)
	if !installed {
		return false, unit, service.State{}
	}
	kind, err := service.Detect()
	if err != nil {
		return true, unit, service.State{}
	}
	return true, unit, service.Started(kind, service.Watch)
}

// watchServiceState is the service block of GET /api/watch.
func watchServiceState() watchService {
	installed, unit, st := watchStarted()
	svc := watchService{Installed: installed, Unit: unit}
	if !installed || !st.Known {
		return svc
	}
	running := st.Running
	svc.Running = &running
	if st.Running && !st.Since.IsZero() {
		at := st.Since.UTC()
		svc.Since = &at
	}
	return svc
}

// fileState is what restartLog needs to know about the config file at one
// moment: what it holds, its modification time, and when it last changed.
type fileState struct {
	rev     string
	mtime   time.Time
	changed time.Time
}

// readFileState reads it, with ok false when the file cannot be read.
func readFileState(path string) (fileState, bool) {
	mtime, changed := fileTimes(path)
	rev, err := config.ReadRevision(path)
	if changed.IsZero() || err != nil {
		return fileState{}, false
	}
	return fileState{rev: rev.String(), mtime: mtime, changed: changed}, true
}

// restartLog remembers which of serve's own saves needed watch restarted, so
// a save that did not — wake targets, backup, doctor — does not read as
// pending only because it changed the file.
//
// A file is serve's own write while it holds what serve wrote and keeps the
// modification time it had then. Content alone is not enough: content serve
// wrote, replaced by an edit and then put back, is a change watch may have
// missed. A chmod moves neither, so it is not a change.
//
// Anything else, from an editor, a copy put in place, or a save made before
// serve itself restarted, is assumed to need a restart, because nothing says
// what it changed. When it changed is fixed the first time serve sees it, so
// a later chmod, hard link or extended attribute, which move only the
// status-change time, does not move it again.
type restartLog struct {
	mu sync.Mutex
	// written is the revision serve last wrote and writtenMtime the
	// modification time the file had right after.
	written      string
	writtenMtime time.Time
	// seen is the last file state that was not serve's own, with its change
	// time as first read.
	seen fileState
	// needed is when the latest change that needs watch restarted was made.
	needed time.Time
}

// outsideChange is when a file state serve did not write changed, or zero
// when serve did write it. l.mu is held.
func (l *restartLog) outsideChange(f fileState) time.Time {
	if f.rev == l.written && f.mtime.Equal(l.writtenMtime) {
		return time.Time{}
	}
	if f.rev == l.seen.rev && f.mtime.Equal(l.seen.mtime) {
		return l.seen.changed
	}
	l.seen = f
	return f.changed
}

// saved records one save by serve. before is the file as the save found it;
// after is the revision of what serve wrote, equal to before.rev when the save
// changed nothing, and afterMtime the file's modification time once written.
func (l *restartLog) saved(before fileState, after string, afterMtime time.Time, needsWatch bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.needed = later(l.needed, l.outsideChange(before))
	if after == before.rev {
		return
	}
	l.written, l.writtenMtime = after, afterMtime
	if needsWatch {
		// Taken after the write returned, so never earlier than the write.
		l.needed = later(l.needed, time.Now())
	}
}

// changedAt is when the file last changed in a way watch has to restart for,
// given its state now. Zero means no such change is known.
func (l *restartLog) changedAt(f fileState) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return later(l.needed, l.outsideChange(f))
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// needsWatchRestart says whether a save's restart_needed includes the watch
// service. Every list that is not empty does today; this keeps it true if one
// ever names only something else.
func needsWatchRestart(restart []string) bool {
	return slices.Contains(restart, "watch")
}

// restartPending answers whether the running watch service started before the
// last change to path that it has to restart for. Nil is "cannot tell", and
// the dashboard falls back to remembering the save itself: no service, one
// that is not running, a supervisor that gives no start time, or a file the
// service would not read.
//
// With a start time to the microsecond (systemd 248+, launchd) the two are
// compared exactly. With whole seconds only, a change in the same second as
// the start cannot be ordered against it and counts as pending: saying
// "restart" once too often costs a restart, and saying "running" when it is
// not leaves the change unapplied with nothing to say so.
func (s *Server) restartPending(path string) *bool {
	if s.demo {
		// The demo's watch tab shows no service installed, the state doctor
		// warns about, so the demo cannot tell either.
		return nil
	}
	if path == "" || !watchReadsFile(path) {
		return nil
	}
	installed, _, st := watchStarted()
	if !installed || !st.Known || !st.Running || st.Since.IsZero() {
		return nil
	}
	// Under the save lock, so a save between its write and its record is not
	// read as somebody else's change.
	saveMu.Lock()
	f, ok := readFileState(path)
	var at time.Time
	if ok {
		at = s.restarts.changedAt(f)
	}
	saveMu.Unlock()
	if !ok {
		return nil
	}
	var pending bool
	switch {
	case at.IsZero():
	case st.Precise:
		pending = at.After(st.Since)
	default:
		pending = !at.Truncate(time.Second).Before(st.Since)
	}
	return &pending
}

// watchReadsFile reports whether path is the file the watch service reads.
// The unit runs `watch start` with no --config and none of serve's
// environment, so the one file it is sure to read is the XDG path. A serve
// pointed elsewhere is answering about a file watch may never open.
func watchReadsFile(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	return abs == filepath.Join(home, ".config", "homebutler", "config.yaml")
}
