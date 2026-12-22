package deliberate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// begun are the actions this process has begun and not ended, by start. As with
// mine, its own pid in a record says nothing after a restart of the container
// homebutler runs in.
var begun sync.Map

// going reports whether the action has not ended yet. One that was killed is
// taken to be going for a moment: docker may finish what it was asked for.
func (r record) going() bool {
	age := now().Sub(r.Start)
	if !r.End.IsZero() || age < -skew || age > longest {
		return false
	}
	if age < unfinished {
		return true
	}
	if r.Pid == os.Getpid() {
		_, ok := begun.Load(r.Start.UnixNano())
		return ok
	}
	return util.ProcessAlive(r.Pid)
}

// startsAgain is whether the action leaves the container running.
func (r record) startsAgain() bool {
	return r.Action != "stop" && r.Action != "uninstall" && r.Action != "purge"
}

// leadsTo reports whether next found the container as r left it, with no other
// run in between. Both have succeeded, next is the later one, and between are
// the records of the time from one to the other.
func (r record) leadsTo(next record, between []record) bool {
	if r.Failed || next.Failed {
		return false
	}
	switch {
	case r.startsAgain():
		// No skew here. The run a restart policy starts after a crash begins
		// at least 100ms after the one r started, and r has returned by then.
		return !next.Run.IsZero() && !next.Run.Before(r.Start) && !next.Run.After(r.End) && r.covers(next.Run)
	case r.Action == "stop":
		last := next.last()
		return !last.IsZero() && sameRun(last, r.last())
	}
	// The container was removed, and next made another. No run tells the two
	// belong together, so there must have been no container in between.
	for _, b := range between {
		if !b.last().IsZero() || b.startsAgain() && !b.Failed {
			return false
		}
	}
	return next.last().IsZero() && next.startsAgain() && next.Action != "restart"
}

// last is when the last run the container had when the action began had started.
func (r record) last() time.Time {
	if r.Run.IsZero() {
		return r.Was
	}
	return r.Run
}

// load reads a container's records, oldest first.
func load(container string) []record {
	var rs []record
	for _, p := range records(container) {
		if r, ok := read(p); ok {
			rs = append(rs, r)
		}
	}
	return rs
}

// LeftDown reports whether a container that is down, and whose last run started
// at run, should have been started again by homebutler and was not: the restart
// failed or was killed, or so was the job that had stopped it.
func LeftDown(container string, run time.Time) bool {
	if run.IsZero() {
		return false
	}
	if _, going, held := Held(container, run); held {
		return !going
	}
	left := false
	for _, r := range load(container) {
		if !r.Run.IsZero() && sameRun(r.Run, run) {
			// The last one counts: it may have been stopped on purpose since.
			left = r.startsAgain() && !r.going() && (r.Failed || r.End.IsZero())
		}
	}
	return left
}

// Acting returns the containers that homebutler was working on at some moment
// since the given time: restarting, stopping, removing, installing or restoring
// them. How docker lists one then is how it is in the middle of that, so it is
// judged when the action is over. A killed action counts for half a minute.
//
// The value is false when the action found the container down and homebutler had
// not put it down, so that something else had.
func Acting(since time.Time) map[string]bool {
	out := map[string]bool{}
	d, ok := dir()
	if !ok {
		return out
	}
	// Holds first: what ends one is recorded as a restart before it goes.
	holds, _ := filepath.Glob(filepath.Join(d, "hold-*.json"))
	for _, p := range holds {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "hold-"), ".json")
		var h hold
		if safeName.MatchString(name) && readInto(p, &h) && !h.Paused && h.going(name) {
			out[name] = true
		}
	}
	entries, _ := os.ReadDir(d)
	recent := map[string]bool{}
	for _, e := range entries {
		if name, start, ok := cutName(e.Name()); ok && safeName.MatchString(name) && start.After(since.Add(-longest-skew)) {
			recent[name] = true
		}
	}
	for name := range recent {
		rs := load(name)
		for i, r := range rs {
			// An end to come is from before the clock was set back.
			if !r.going() && (r.End.Before(since) || r.End.After(now().Add(skew))) {
				continue
			}
			ours := !r.Run.IsZero()
			r.Failed = false // how it ended does not matter to how it began
			for j, before := range rs[:i] {
				ours = ours || !before.startsAgain() && before.leadsTo(r, rs[j+1:i])
			}
			out[name] = out[name] || ours
		}
	}
	return out
}
