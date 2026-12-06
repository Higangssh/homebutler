// Package deliberate remembers the restarts and stops homebutler itself
// performed, so the watcher does not report them as crashes.
//
// A restart asked for from the chat, MCP, the dashboard, the command line or
// an alert rule goes through docker.Restart, which may run in a different
// process from watch start. So each action is a small file of its own under
// ~/.homebutler/watch/deliberate, written before the action and again when
// it returns, with whether it succeeded.
//
// What is excused is only what the action itself did: a death or a start
// between its start and its end, give or take a couple of seconds of clock
// skew, and at most one death per action. A death after the action returned
// is a new one, a failed action excuses nothing, and so a crash right after a
// restart is still a crash.
package deliberate

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// skew allows for the daemon's event time and this process's clock
	// being read a moment apart.
	skew = 2 * time.Second
	// unfinished bounds an action that never wrote its end, such as one
	// whose process was killed: long enough for docker's stop timeout.
	unfinished = 30 * time.Second
	// longest is the longest an action can sensibly have taken. A record
	// claiming longer, or starting in the future, is not trusted.
	longest = 10 * time.Minute
	// keep is how long a record is kept before it is pruned.
	keep = time.Hour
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

// now is the clock. A test sets it.
var now = time.Now

// safeName is a container name docker accepts, which is also a safe file
// name: no separator, no leading dot, no '@', which separates the name from
// the action's own token so two actions on one container do not overwrite
// each other's record.
var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

type record struct {
	Action string    `json:"action"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end,omitzero"`
	// Failed is an action that returned an error. It excuses nothing.
	Failed bool `json:"failed,omitempty"`
	// Died is set once a death has been excused by this record.
	Died bool `json:"died,omitempty"`
}

func dir() (string, bool) {
	d, err := Dir()
	return d, err == nil
}

// Begin records that homebutler is about to act on a container, and returns
// the function that records how it finished. It is best effort: a record
// that cannot be written leaves the action to be reported as any death is.
func Begin(action, container string) (done func(ok bool)) {
	d, ok := dir()
	if !ok || !safeName.MatchString(container) {
		return func(bool) {}
	}
	prune(d)
	r := record{Action: action, Start: now()}
	p := filepath.Join(d, "docker-"+container+"@"+strconv.FormatInt(r.Start.UnixNano(), 10)+".json")
	if write(p, r) != nil {
		return func(bool) {}
	}
	return func(ok bool) {
		// Read back first: the watcher may have marked the death while
		// the action ran.
		if cur, found := read(p); found {
			r = cur
		}
		r.End, r.Failed = now(), !ok
		_ = write(p, r)
	}
}

// prune removes records older than keep.
func prune(d string) {
	entries, err := os.ReadDir(d)
	if err != nil {
		return
	}
	cutoff := now().Add(-keep)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "docker-") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(d, e.Name()))
		}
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

func read(p string) (record, bool) {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return record{}, false
	}
	f, err := os.Open(p)
	if err != nil {
		return record{}, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFile))
	if err != nil {
		return record{}, false
	}
	var r record
	if json.Unmarshal(data, &r) != nil || r.Start.IsZero() {
		return record{}, false
	}
	return r, true
}

// covers reports whether at falls inside what the action itself did.
func (r record) covers(at time.Time) bool {
	if r.Failed || r.Start.After(now().Add(skew)) {
		return false
	}
	end := r.End
	switch {
	case end.IsZero():
		end = r.Start.Add(unfinished)
	case end.Before(r.Start), end.Sub(r.Start) > longest:
		return false
	}
	return !at.Before(r.Start.Add(-skew)) && !at.After(end.Add(skew))
}

func records(container string) []string {
	d, ok := dir()
	if !ok || !safeName.MatchString(container) {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(d, "docker-"+container+"@*.json"))
	return paths
}

// During reports whether at falls inside a restart or stop homebutler
// performed on the container, and which. It is for a start time, which a
// restart sets once, or a state a poll saw.
func During(container string, at time.Time) (string, bool) {
	for _, p := range records(container) {
		if r, ok := read(p); ok && r.covers(at) {
			return r.Action, true
		}
	}
	return "", false
}

// ClaimDeath reports whether a death at the given time was the one a
// restart or stop homebutler performed caused, and marks that action's
// death as accounted for: an action excuses one death, and a second one in
// its window is a crash.
func ClaimDeath(container string, at time.Time) (string, bool) {
	for _, p := range records(container) {
		r, ok := read(p)
		if !ok || r.Died || !r.covers(at) {
			continue
		}
		r.Died = true
		_ = write(p, r)
		return r.Action, true
	}
	return "", false
}
