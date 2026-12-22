// Package deliberate remembers the restarts, stops and removals homebutler
// itself performed, so the watcher does not report them as crashes.
//
// A restart asked for from the chat, MCP, the dashboard, the command line or
// an alert rule goes through docker.Restart, and an app's uninstall, purge or
// reinstall through the install package, which may run in a different process
// from watch start. So each action is a small file of its own under
// ~/.homebutler/watch/deliberate, written before the action and again when
// it returns, with whether it succeeded.
//
// What is excused is only what the action itself did: the death of the run
// that was going when it began, and the start of the run it began. That run
// has to have been running, and to have started before the action did; the
// death has to fall between the action's start and end, give or take a
// moment of clock skew; and an action excuses one death. The death of the run
// a restart started is a crash, however soon it comes, and a failed action
// excuses nothing. The event monitor also needs docker's kill of the run
// inside the action, so a run that exits on its own before the action
// signals it is a crash. watch check needs the run it last saw to be the one
// the action recorded, so a crash before the action is reported. Of several
// actions since that check, each has to have found what the one before it left.
//
// An action that was to start the container again and failed, or was killed on
// the way, does not excuse a container that is still down after it.
//
// Known limits. The state watcher behind alerts --watch and the container
// state lines sees no kill events, so a run that exits on its own between
// the action beginning and docker signalling it, a moment, is excused
// there. The other limits report more, not less: an action by container ID
// rather than name is not matched to the watched name, and a docker daemon
// whose clock runs behind this machine's, as Docker Desktop's, colima's or a
// remote one can, puts the action's own kill and death before its start.
//
// The records are this user's. What a backup, restore or update of another user
// is doing is in shared.go; a restart or stop of theirs is reported.
package deliberate

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// skew allows for docker's record of a death and the end of the command
	// that caused it being read a moment apart. Nothing is allowed before
	// the start: the action's death cannot come before the action, and a
	// crash just before it is a crash.
	skew = 500 * time.Millisecond
	// unfinished bounds an action that never wrote its end and whose process
	// is not seen running: it was killed, or runs in another container.
	unfinished = 30 * time.Second
	// longest is the longest an action can sensibly have taken. A record
	// claiming longer, or starting in the future, is not trusted.
	longest = 10 * time.Minute
	// keep is how long a record is kept, and how old one can be and still
	// excuse anything: watch check may run once a day, or once a week. keepMost
	// is how many are kept for one container, the newest ones.
	keep     = 8 * 24 * time.Hour
	keepMost = 100
	// leftover is when a lock or a half-written file has been left behind.
	leftover = time.Hour
	// lockWait bounds how long a record waits for another process holding
	// it, and lockStale is when a lock left behind is taken over.
	lockWait  = 2 * time.Second
	lockStale = 10 * time.Second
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
	// Run is when the run the action is meant to end started, read when it
	// began, and only when the container's status was running: one that
	// was stopped, restarting in backoff or paused has no run for the
	// action to end, and no death is the action's.
	Run time.Time `json:"run,omitzero"`
	// Was is when the last run of a container without a Run had started. Zero
	// when there was no container, or, from an older version, always.
	Was time.Time `json:"was,omitzero"`
	// Pid is the process that acts. Older versions wrote none.
	Pid int `json:"pid,omitempty"`
}

func dir() (string, bool) {
	d, err := Dir()
	return d, err == nil
}

// Begin records that homebutler is about to act on a container, whose
// running run started at run (zero when it was not running, or that is not
// known), and returns the function that records how it finished. It is best
// effort: a record that cannot be written leaves the action to be reported
// as any death is.
func Begin(action, container string, run time.Time) (done func(ok bool)) {
	return begin(container, record{Action: action, Run: run})
}

// BeginDown is Begin for a container that is not running, whose last run started
// at was, or that is not there, with a zero was. It excuses no death.
func BeginDown(action, container string, was time.Time) (done func(ok bool)) {
	return begin(container, record{Action: action, Was: was})
}

func begin(container string, r record) (done func(ok bool)) {
	d, ok := dir()
	if !ok || !safeName.MatchString(container) {
		return func(bool) {}
	}
	prune(d)
	r.Start, r.Pid = now(), os.Getpid()
	p := filepath.Join(d, "docker-"+container+"@"+strconv.FormatInt(r.Start.UnixNano(), 10)+".json")
	if write(p, r) != nil {
		return func(bool) {}
	}
	begun.Store(r.Start.UnixNano(), true)
	return func(ok bool) {
		defer begun.Delete(r.Start.UnixNano())
		// Read back first, under the lock: the watcher may have marked the
		// death while the action ran.
		err := locked(p, func() {
			if cur, found := read(p); found {
				r = cur
			}
			r.End, r.Failed = now(), !ok
			_ = write(p, r)
		})
		if err != nil {
			// No lock: written anyway. A death mark another process wrote
			// may be lost, which reports one death more; leaving the end
			// unwritten would excuse deaths for half a minute after a
			// restart that may have failed.
			r.End, r.Failed = now(), !ok
			_ = write(p, r)
		}
	}
}

// prune removes records older than keep, and all but the newest of a container.
func prune(d string) {
	entries, err := os.ReadDir(d)
	if err != nil {
		return
	}
	of := map[string][]string{} // by container, oldest first
	for _, e := range entries {
		// Records, their locks, and temp files a crash left mid-write.
		if !strings.HasPrefix(e.Name(), "docker-") && !strings.HasPrefix(e.Name(), ".deliberate-") {
			continue
		}
		name, _, isRecord := cutName(e.Name())
		age := leftover
		if isRecord {
			age = keep
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(now().Add(-age)) {
			_ = os.Remove(filepath.Join(d, e.Name()))
		} else if isRecord {
			of[name] = append(of[name], e.Name())
		}
	}
	for _, names := range of {
		for len(names) > keepMost {
			_ = os.Remove(filepath.Join(d, names[0]))
			names = names[1:]
		}
	}
}

// cutName reads the container and the start out of the name of a record.
func cutName(file string) (container string, start time.Time, ok bool) {
	rest, isRecord := strings.CutPrefix(file, "docker-")
	rest, isJSON := strings.CutSuffix(rest, ".json")
	container, at, found := strings.Cut(rest, "@")
	ns, err := strconv.ParseInt(at, 10, 64)
	return container, time.Unix(0, ns), isRecord && isJSON && found && err == nil
}

func write(p string, r any) error {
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
	var r record
	if !readInto(p, &r) || r.Start.IsZero() {
		return record{}, false
	}
	return r, true
}

func readInto(p string, v any) bool {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFile))
	return err == nil && json.Unmarshal(data, v) == nil
}

// covers reports whether at falls inside what the action itself did.
func (r record) covers(at time.Time) bool {
	if r.Failed || r.Start.After(now().Add(skew)) || now().Sub(r.Start) > keep {
		return false
	}
	end := r.End
	switch {
	case end.IsZero():
		end = r.Start.Add(unfinished)
		if r.going() && end.Before(now()) {
			end = now()
		}
	case end.Before(r.Start), end.Sub(r.Start) > longest:
		return false
	}
	return !at.Before(r.Start) && !at.After(end.Add(skew))
}

// records are a container's, oldest first: their names have the start in them.
func records(container string) []string {
	d, ok := dir()
	if !ok || !safeName.MatchString(container) {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(d, "docker-"+container+"@*.json"))
	return paths
}

// Started reports whether a run that started at the given time is the one
// a restart homebutler performed started, in place of the run that started
// at prevRun: the run seen last has to be the one the restart was recorded
// ending. An install or an update that replaced the app's container is such a
// restart. A crash before the restart started another run first, and a restart
// of a container that was down ended none, so neither is excused.
//
// There may have been more than one action since prevRun was seen. Then the
// first has to have ended that run, and each other to have found the container
// as the one before it left it, so a crash between two of them is not excused.
func Started(container string, prevRun, at time.Time) (string, bool) {
	rs := load(container)
	reached := make([]bool, len(rs))
	for i, r := range rs {
		reached[i] = !r.Failed && !r.Run.IsZero() && sameRun(r.Run, prevRun)
		for j := 0; j < i && !reached[i]; j++ {
			reached[i] = reached[j] && rs[j].leadsTo(r, rs[j+1:i])
		}
		if reached[i] && r.startsAgain() && r.covers(at) {
			return r.Action, true
		}
	}
	return "", false
}

// Stopped reports whether a container that is down now was put down by an
// action homebutler performed: the run that ended started before the action
// began, the container was running then, and it ended at a time the action
// covers. A run the action itself started, which died after, is not, and nor
// is one that homebutler should have followed with another; see LeftDown.
func Stopped(container string, runStarted, finished time.Time) (string, bool) {
	if by, ok := trying(container); ok {
		return by, true
	}
	for _, p := range records(container) {
		if r, ok := read(p); ok && r.excuses(runStarted, finished) && !LeftDown(container, runStarted) {
			return r.Action, true
		}
	}
	return "", false
}

// excuses is the rule for a death: the action recorded the run that was
// going when it began, the death falls inside the action, and, when the
// start of the run that died is known, it is that run. The run is the
// record's, read before the action, not one read after the death, when a
// restart policy may already have started another.
func (r record) excuses(runStarted, died time.Time) bool {
	if r.Run.IsZero() || !r.covers(died) {
		return false
	}
	return runStarted.IsZero() || sameRun(runStarted, r.Run)
}

// sameRun compares two reads of one start time, which docker reports to the
// nanosecond.
func sameRun(a, b time.Time) bool {
	d := a.Sub(b)
	return d > -time.Millisecond && d < time.Millisecond
}

// ClaimDeath reports whether a death at the given time was the one a
// restart or stop homebutler performed caused, and marks that action's
// death as accounted for: an action excuses one death, and a second one is
// a crash. runStarted is when the run that died had started, when that is
// known; a run that started after the action began is one it started, and
// its death is a crash.
//
// killed is when docker last signalled the container before this death: a
// restart or a stop kills the run it ends, and a run that dies on its own
// gets no kill. A death with no kill inside the action is not the action's.
func ClaimDeath(container string, died, runStarted, killed time.Time) (string, bool) {
	if by, ok := trying(container); ok {
		return by, true
	}
	for _, p := range records(container) {
		if r, ok := read(p); !ok || r.Died || !r.excuses(runStarted, died) {
			continue // spares a lock on each of them
		}
		action, claimed := "", false
		_ = locked(p, func() {
			r, ok := read(p)
			if !ok || r.Died || !r.excuses(runStarted, died) || killed.Before(r.Start) || killed.After(died) {
				return
			}
			r.Died = true
			if write(p, r) == nil {
				action, claimed = r.Action, true
			}
		})
		if claimed {
			return action, true
		}
	}
	return claimShared(container, died, killed)
}

var mu sync.Mutex

// locked runs fn holding a lock on the record: a mutex in this process and
// a lock file across processes, so a claim and an end written at once do
// not lose one another. A lock that cannot be had within lockWait is an
// error and fn does not run; the caller treats the record as unread.
func locked(p string, fn func()) error {
	mu.Lock()
	defer mu.Unlock()
	lock := p + ".lock"
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			break
		}
		if info, serr := os.Stat(lock); serr == nil && time.Since(info.ModTime()) > lockStale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer func() { _ = os.Remove(lock) }()
	fn()
	return nil
}
