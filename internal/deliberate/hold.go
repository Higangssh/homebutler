package deliberate

import (
	"os"
	"path/filepath"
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
// A hold with no run is about the container's name, whatever has it: an update
// replaces the container, and tries the new one before it is sure of it. Such a
// hold ends with the process that made it.
type hold struct {
	By  string    `json:"by"`
	Pid int       `json:"pid"`
	Run time.Time `json:"run"`
	At  time.Time `json:"at"`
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
		_ = write(p, hold{By: by, Pid: os.Getpid(), Run: run, At: now()})
	}
}

// Release ends a hold, whichever process made it.
func Release(container string) {
	if p, ok := holdPath(container); ok {
		_ = os.Remove(p)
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
	going = util.ProcessAlive(h.Pid) && now().Sub(h.At) < longestHold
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
