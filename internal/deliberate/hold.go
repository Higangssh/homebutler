package deliberate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/util"
)

// A hold says that a container is down because a job of homebutler, such as a
// restore, needs it down, and that the job starts it again. Without it a
// self-heal rule restarted the container in the middle of the job, on data that
// was half replaced.
//
// It is about one run: the last one the container had. Once the container has
// run again, whoever started it, the hold means nothing.
//
// A hold with no run is about the container's name, whatever has it: an update
// replaces the container, and tries the new one before it is sure of it. Such a
// hold ends with the process that made it.
//
// A pause is a hold too: a backup freezes the containers that write to the data
// while it copies it.
type hold struct {
	By  string    `json:"by"`
	Pid int       `json:"pid"`
	Run time.Time `json:"run"`
	At  time.Time `json:"at"`
	// Paused says that the container was paused and not stopped, or is about to
	// be, and Confirmed that it is no longer only about to.
	Paused    bool `json:"paused,omitempty"`
	Confirmed bool `json:"confirmed,omitempty"`
	// Locked says that the job has a lock on this file for as long as it goes
	// on. That is certain, where a pid may be another process's by now.
	Locked bool `json:"locked,omitempty"`
}

// longestHold is when a job is taken to be gone even though a process has its
// pid: pids are used again.
const longestHold = 24 * time.Hour

func holdPath(container string) (string, bool) {
	d, ok := dir()
	return filepath.Join(d, "hold-"+container+".json"), ok && safeName.MatchString(container)
}

// Hold records that the job named by is about to stop a container whose last
// run started at run. Best effort, like Begin.
func Hold(container, by string, run time.Time) {
	if p, ok := holdPath(container); ok {
		mine.Store(container, true)
		_ = write(p, hold{By: by, Pid: os.Getpid(), Run: run, At: now()})
	}
}

// HoldPaused is Hold for a container that is about to be paused. free is false
// when another job that is going has a hold on it, which is left as it is. file
// is what says so, or "" when it could not be written.
func HoldPaused(container, by string, run time.Time) (file string, free bool) {
	p, ok := holdPath(container)
	if !ok {
		return "", true
	}
	h := hold{By: by, Pid: os.Getpid(), Run: run, At: now(), Paused: true}
	if placePause(p, container, h, os.Link) == nil {
		return p, true
	}
	if _, going, held := Held(container, run); held && going {
		return "", false
	}
	if placePause(p, container, h, os.Rename) != nil {
		return "", true
	}
	return p, true
}

// ConfirmPaused adds to what HoldPaused wrote that the container is paused.
func ConfirmPaused(container string) {
	p, ok := holdPath(container)
	var h hold
	if ok && readInto(p, &h) {
		h.Confirmed = true
		_ = placePause(p, container, h, os.Rename)
	}
}

// pauseLocks are the open files of the pauses this process has a lock on, by path.
var pauseLocks sync.Map

func unlockPause(p string) {
	if f, ok := pauseLocks.LoadAndDelete(p); ok {
		_ = f.(*os.File).Close()
	}
}

// placePause writes the hold beside p, locked, and has place put it there.
func placePause(p, container string, h hold, place func(from, to string) error) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".deliberate-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	// Windows does not rename a file that is open.
	h.Locked = runtime.GOOS != "windows" && filelock.Try(f) == nil
	data, err := json.Marshal(h)
	if err == nil {
		_, err = f.Write(data)
	}
	if !h.Locked {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err == nil {
		err = place(f.Name(), p)
	}
	if err != nil {
		_ = f.Close()
		return err
	}
	mine.Store(container, true)
	unlockPause(p)
	if h.Locked {
		pauseLocks.Store(p, f)
	}
	return nil
}

// GiveUp marks a hold as one whose job does not end it any more, although the
// process that made it lives on.
func GiveUp(container string) {
	mine.Delete(container)
	p, ok := holdPath(container)
	var h hold
	if ok && readInto(p, &h) {
		h.Pid, h.Locked = 0, false
		_ = write(p, h)
	}
	unlockPause(p)
}

// A Pause is a container a job paused and has not resumed.
type Pause struct {
	Container string
	By        string
	Run       time.Time // when the run that was paused started
	At        time.Time
	// Confirmed is false when the job was only about to pause it.
	Confirmed bool
	// Going is whether the job may still resume it.
	Going bool
}

// Pauses lists them, by container.
func Pauses() []Pause {
	d, ok := dir()
	if !ok {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(d, "hold-*.json"))
	var out []Pause
	for _, p := range paths {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "hold-"), ".json")
		var h hold
		if safeName.MatchString(name) && readInto(p, &h) && h.Paused {
			out = append(out, Pause{Container: name, By: h.By, Run: h.Run, At: h.At, Confirmed: h.Confirmed, Going: h.going(name)})
		}
	}
	return out
}

// PausedDuring calls look, which asks how the containers are, and returns the ones
// that a running job may have had paused at that moment and resumes again. They
// are as good as running.
func PausedDuring(look func()) map[string]bool {
	out := map[string]bool{}
	add := func() {
		for _, p := range Pauses() {
			if p.Going {
				out[p.Container] = true
			}
		}
	}
	// Before, for a pause that ends meanwhile, and after, for one that begins.
	add()
	look()
	add()
	return out
}

// Release ends a hold, whichever process made it.
func Release(container string) {
	mine.Delete(container)
	if p, ok := holdPath(container); ok {
		_ = os.Remove(p)
		unlockPause(p)
	}
}

// Held reports whether a container that is down, and whose last run started at
// run, is held, by what, and whether that job is still going. run is zero for a
// container that is not there. A job that was killed never starts the container
// again, and the data it was working on may be half replaced, so its hold still
// counts.
func Held(container string, run time.Time) (by string, going, held bool) {
	p, ok := holdPath(container)
	var h hold
	if !ok || !readInto(p, &h) {
		return "", false, false
	}
	going = h.going(container)
	if h.Run.IsZero() && going {
		return h.By, true, true
	}
	if h.Run.IsZero() || !sameRun(h.Run, run) {
		return "", false, false
	}
	return h.By, going, true
}

// trying reports a hold on whatever has the container's name: the job is finding
// out whether it stays up, and says so itself when it does not.
func trying(container string) (by string, ok bool) {
	by, going, held := Held(container, time.Time{})
	return by, going && held
}

// mine are the containers this process has a hold on. homebutler in a container
// has the same pid each time that starts, so the pid of a hold that a killed one
// left there says nothing.
var mine sync.Map

func (h hold) going(container string) bool {
	if h.Locked {
		p, _ := holdPath(container)
		f, err := os.Open(p)
		if err != nil {
			return true // it was there a moment ago, so its job has just ended it
		}
		defer func() { _ = f.Close() }()
		switch err := filelock.Try(f); {
		case err == nil:
			return false
		case filelock.Held(err):
			return true
		}
	}
	if h.Pid == os.Getpid() {
		if _, ok := mine.Load(container); !ok {
			return false
		}
	}
	return util.ProcessAlive(h.Pid) && now().Sub(h.At) < longestHold
}
