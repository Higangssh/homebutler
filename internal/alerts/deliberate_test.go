package alerts

import (
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/docker"
)

func useDeliberateDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })
}

type run struct{ started, finished time.Time }

// runs makes docker say when each container's last run started and ended.
func runs(t *testing.T, r map[string]run) {
	t.Helper()
	saved := lastRun
	lastRun = func(name string) (time.Time, time.Time, bool) {
		x, ok := r[name]
		return x.started, x.finished, ok
	}
	t.Cleanup(func() { lastRun = saved })
}

func webState(s string) []docker.Container { return []docker.Container{{Name: "web", State: s}} }

// The stop a restart homebutler performed is not reported, going down or
// coming back, however late the poll sees it. A run the restart started that
// is down afterwards died after it, and is a crash.
func TestARestartHomebutlerPerformedIsNotAContainerAlert(t *testing.T) {
	useDeliberateDir(t)
	prev := newPrevState()
	ch := make(chan Event, 16)
	r := map[string]run{}
	runs(t, r)

	oldRun := time.Now().Add(-time.Hour)
	emitContainerChanges(WatchConfig{}, prev, webState("running"), time.Now(), ch)
	done := deliberate.Begin("restart", "web", oldRun)
	r["web"] = run{started: oldRun, finished: time.Now()} // the restart ends the old run
	emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now().Add(time.Minute), ch)
	newRun := time.Now()
	done(true)
	emitContainerChanges(WatchConfig{}, prev, webState("running"), time.Now().Add(2*time.Minute), ch)
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("the restart homebutler performed was reported: %v", got)
	}

	// The run it started dies a moment later, still inside skew of its end.
	r["web"] = run{started: newRun, finished: time.Now()}
	emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now(), ch)
	if got := drain(ch); len(got) != 1 || got[0] != "critical container:web" {
		t.Fatalf("the death of the run the restart started: %v", got)
	}
}

// A poll that saw the restart's own stop must not swallow a crash that
// follows it before the next poll sees the container running.
func TestACrashRightAfterAnExcusedStopIsReported(t *testing.T) {
	useDeliberateDir(t)
	prev := newPrevState()
	ch := make(chan Event, 16)
	r := map[string]run{}
	runs(t, r)

	emitContainerChanges(WatchConfig{}, prev, webState("running"), time.Now(), ch)
	oldRun := time.Now().Add(-time.Hour)
	done := deliberate.Begin("restart", "web", oldRun)
	r["web"] = run{started: oldRun, finished: time.Now()}
	emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now(), ch)
	newRun := time.Now()
	done(true)
	r["web"] = run{started: newRun, finished: time.Now().Add(5 * time.Second)}
	emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now().Add(10*time.Second), ch)
	if got := drain(ch); len(got) != 1 || got[0] != "critical container:web" {
		t.Fatalf("the crash after the restart: %v", got)
	}
}

// A stop homebutler performed stays excused however late the poll is; a
// restart that failed, or one of a container that was already down,
// excuses nothing.
func TestAStopStaysExcusedAndOthersDoNot(t *testing.T) {
	useDeliberateDir(t)
	r := map[string]run{}
	runs(t, r)
	ch := make(chan Event, 16)

	prev := newPrevState()
	emitContainerChanges(WatchConfig{}, prev, webState("running"), time.Now(), ch)
	oldRun := time.Now().Add(-time.Hour)
	done := deliberate.Begin("stop", "web", oldRun)
	r["web"] = run{started: oldRun, finished: time.Now()}
	done(true)
	for i := 1; i <= 3; i++ {
		emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now().Add(time.Duration(i)*time.Minute), ch)
	}
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("a stop homebutler performed was reported: %v", got)
	}

	for name, running := range map[string]bool{"failed": true, "wasdown": false} {
		prev = newPrevState()
		c := []docker.Container{{Name: name, State: "running"}}
		emitContainerChanges(WatchConfig{}, prev, c, time.Now(), ch)
		was := time.Now().Add(-time.Hour)
		since := was
		if !running {
			since = time.Time{}
		}
		end := deliberate.Begin("restart", name, since)
		r[name] = run{started: was, finished: time.Now()}
		end(name != "failed")
		c[0].State = "exited"
		emitContainerChanges(WatchConfig{}, prev, c, time.Now(), ch)
		if got := drain(ch); len(got) != 1 {
			t.Errorf("%s: %v; want the death reported", name, got)
		}
	}
}
