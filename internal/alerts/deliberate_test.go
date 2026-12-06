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

// stoppedAt makes docker say a container last stopped at the given time.
func stoppedAt(t *testing.T, times map[string]time.Time) {
	t.Helper()
	saved := finishedAt
	finishedAt = func(name string) (time.Time, bool) {
		at, ok := times[name]
		return at, ok
	}
	t.Cleanup(func() { finishedAt = saved })
}

func webState(s string) []docker.Container { return []docker.Container{{Name: "web", State: s}} }

// A restart homebutler performed is reported neither going down nor coming
// back; a crash of the same container afterwards still is.
func TestARestartHomebutlerPerformedIsNotAContainerAlert(t *testing.T) {
	useDeliberateDir(t)
	cfg := WatchConfig{}
	prev := newPrevState()
	ch := make(chan Event, 16)
	died := map[string]time.Time{}
	stoppedAt(t, died)

	emitContainerChanges(cfg, prev, webState("running"), time.Now(), ch)
	done := deliberate.Begin("restart", "web")
	died["web"] = time.Now()
	done(true)
	// The poll lands a minute later: judged by when docker says it stopped.
	emitContainerChanges(cfg, prev, webState("exited"), time.Now().Add(time.Minute), ch)
	emitContainerChanges(cfg, prev, webState("running"), time.Now().Add(2*time.Minute), ch)
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("a restart homebutler performed was reported: %v", got)
	}

	died["web"] = time.Now().Add(10 * time.Minute)
	emitContainerChanges(cfg, prev, webState("restarting"), time.Now().Add(10*time.Minute), ch)
	emitContainerChanges(cfg, prev, webState("running"), time.Now().Add(11*time.Minute), ch)
	if got := drain(ch); len(got) != 2 {
		t.Fatalf("a crash after it was not reported: %v", got)
	}
}

// A poll that saw the restart's own stop must not swallow a crash that
// follows it before the next poll sees the container running.
func TestACrashRightAfterAnExcusedStopIsReported(t *testing.T) {
	useDeliberateDir(t)
	prev := newPrevState()
	ch := make(chan Event, 16)
	died := map[string]time.Time{}
	stoppedAt(t, died)

	emitContainerChanges(WatchConfig{}, prev, webState("running"), time.Now(), ch)
	done := deliberate.Begin("restart", "web")
	died["web"] = time.Now()
	emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now(), ch)
	done(true)
	// Up again, then down again between two polls.
	died["web"] = time.Now().Add(5 * time.Second)
	emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now().Add(10*time.Second), ch)
	if got := drain(ch); len(got) != 1 || got[0] != "critical container:web" {
		t.Fatalf("the crash after the restart: %v", got)
	}
}

// A stop homebutler performed stays excused however late the poll is, and
// a restart that failed excuses nothing.
func TestAStopStaysExcusedAndAFailedRestartDoesNot(t *testing.T) {
	useDeliberateDir(t)
	died := map[string]time.Time{}
	stoppedAt(t, died)

	prev := newPrevState()
	ch := make(chan Event, 16)
	emitContainerChanges(WatchConfig{}, prev, webState("running"), time.Now(), ch)
	done := deliberate.Begin("stop", "web")
	died["web"] = time.Now()
	done(true)
	for i := 1; i <= 3; i++ {
		emitContainerChanges(WatchConfig{}, prev, webState("exited"), time.Now().Add(time.Duration(i)*time.Minute), ch)
	}
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("a stop homebutler performed was reported: %v", got)
	}

	prev = newPrevState()
	emitContainerChanges(WatchConfig{}, prev, []docker.Container{{Name: "api", State: "running"}}, time.Now(), ch)
	failed := deliberate.Begin("restart", "api")
	died["api"] = time.Now()
	failed(false)
	emitContainerChanges(WatchConfig{}, prev, []docker.Container{{Name: "api", State: "exited"}}, time.Now(), ch)
	if got := drain(ch); len(got) != 1 {
		t.Fatalf("a failed restart excused the death: %v", got)
	}
}
