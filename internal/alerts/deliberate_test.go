package alerts

import (
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/docker"
)

// A restart homebutler performed is reported neither going down nor coming
// back; a crash of the same container afterwards still is.
func TestARestartHomebutlerPerformedIsNotAContainerAlert(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	cfg := WatchConfig{}
	prev := newPrevState()
	ch := make(chan Event, 16)
	state := func(s string) []docker.Container { return []docker.Container{{Name: "web", State: s}} }

	emitContainerChanges(cfg, prev, state("running"), time.Now(), ch)
	done := deliberate.Begin("restart", "web")
	emitContainerChanges(cfg, prev, state("exited"), time.Now(), ch)
	done()
	emitContainerChanges(cfg, prev, state("running"), time.Now().Add(time.Minute), ch)
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("a restart homebutler performed was reported: %v", got)
	}

	later := time.Now().Add(10 * time.Minute)
	emitContainerChanges(cfg, prev, state("restarting"), later, ch)
	emitContainerChanges(cfg, prev, state("running"), later, ch)
	if got := drain(ch); len(got) != 2 {
		t.Fatalf("a crash after it was not reported: %v", got)
	}
}
