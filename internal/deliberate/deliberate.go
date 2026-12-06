// Package deliberate remembers the restarts and stops homebutler itself
// performed, so the watcher does not report them as crashes.
//
// A restart asked for from the chat, MCP, the dashboard or the command line
// all go through docker.Restart, which may run in a different process from
// watch start. So the record is a small file per container under
// ~/.homebutler/watch/deliberate, written before the action and again when
// it returns. The docker monitor, watch check and the container state
// alerts ask whether a death or a start falls inside that window; one that
// does was asked for, and is not an incident, an alert or a flapping
// restart. The window is the action itself plus a few seconds either side,
// so a crash after it is still a crash.
package deliberate

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	// before and after widen the window for clocks read at slightly
	// different moments: the daemon's event time and this process's.
	before = 2 * time.Second
	after  = 10 * time.Second
	// unfinished bounds a window whose action never wrote its end, such as
	// a process killed mid-restart.
	unfinished = 2 * time.Minute
	// maxFile is far more than a record holds.
	maxFile = 1024
)

// Dir is where records are kept. A test points it elsewhere.
var Dir = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".homebutler", "watch", "deliberate"), nil
}

// safeName is a container name docker accepts, which is also a safe file
// name: no separator, no leading dot.
var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

type record struct {
	Action string    `json:"action"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end,omitzero"`
}

func path(container string) (string, bool) {
	if !safeName.MatchString(container) {
		return "", false
	}
	dir, err := Dir()
	if err != nil {
		return "", false
	}
	return filepath.Join(dir, "docker-"+container+".json"), true
}

// Begin records that homebutler is about to act on a container, and returns
// the function that records it finished. It is best effort: a record that
// cannot be written leaves the action to be reported as it always was.
func Begin(action, container string) (done func()) {
	p, ok := path(container)
	if !ok {
		return func() {}
	}
	r := record{Action: action, Start: time.Now()}
	if write(p, r) != nil {
		return func() {}
	}
	return func() {
		r.End = time.Now()
		_ = write(p, r)
	}
}

func write(p string, r record) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".deliberate-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, p)
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

// During reports whether at falls inside an action homebutler performed on
// the container, and which action it was.
func During(container string, at time.Time) (string, bool) {
	p, ok := path(container)
	if !ok {
		return "", false
	}
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return "", false
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) || err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFile))
	if err != nil {
		return "", false
	}
	var r record
	if json.Unmarshal(data, &r) != nil || r.Start.IsZero() {
		return "", false
	}
	end := r.End
	if end.IsZero() || end.Before(r.Start) {
		end = r.Start.Add(unfinished)
	}
	if at.Before(r.Start.Add(-before)) || at.After(end.Add(after)) {
		return "", false
	}
	return r.Action, true
}
