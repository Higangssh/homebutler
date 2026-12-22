package deliberate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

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
// A pause is a hold too: a backup freezes the containers that write to the data
// while it copies it.
type hold struct {
	By  string    `json:"by"`
	Pid int       `json:"pid"`
	Run time.Time `json:"run"`
	At  time.Time `json:"at"`
	// Paused says that the container was paused and not stopped.
	Paused bool `json:"paused,omitempty"`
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

// HoldPaused is Hold for a container that is paused. It returns the file that
// says so, or "" when it could not be written.
func HoldPaused(container, by string, run time.Time) string {
	p, ok := holdPath(container)
	mine.Store(container, true)
	if !ok || write(p, hold{By: by, Pid: os.Getpid(), Run: run, At: now(), Paused: true}) != nil {
		return ""
	}
	return p
}

// GiveUp marks a hold as one whose job does not end it any more, although the
// process that made it lives on.
func GiveUp(container string) {
	mine.Delete(container)
	p, ok := holdPath(container)
	var h hold
	if ok && readInto(p, &h) {
		h.Pid = 0
		_ = write(p, h)
	}
}

// A Pause is a container a job paused and has not resumed.
type Pause struct {
	Container string
	By        string
	Run       time.Time // when the run that was paused started
	At        time.Time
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
			out = append(out, Pause{Container: name, By: h.By, Run: h.Run, At: h.At, Going: h.going(name)})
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
	}
}

// Held reports whether a container that is down, and whose last run started at
// run, is held, by what, and whether that job is still going. One that was
// killed never starts the container again, and the data it was working on may
// be half replaced, so its hold still counts.
func Held(container string, run time.Time) (by string, going, held bool) {
	p, ok := holdPath(container)
	var h hold
	if !ok || !readInto(p, &h) || !sameRun(h.Run, run) {
		return "", false, false
	}
	return h.By, h.going(container), true
}

// mine are the containers this process has a hold on. homebutler in a container
// has the same pid each time that starts, so the pid of a hold that a killed one
// left there says nothing.
var mine sync.Map

func (h hold) going(container string) bool {
	if h.Pid == os.Getpid() {
		if _, ok := mine.Load(container); !ok {
			return false
		}
	}
	return util.ProcessAlive(h.Pid) && now().Sub(h.At) < longestHold
}
