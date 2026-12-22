package deliberate

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestAHoldIsAboutTheRunItEnded(t *testing.T) {
	dir := useTempDir(t)
	c := clock(t, t0)
	Hold("app", "restore", oldRun)
	if by, going, held := Held("app", oldRun); by != "restore" || !going || !held {
		t.Errorf("held = %q %v %v, want a restore that is going", by, going, held)
	}
	if _, _, held := Held("app", t0); held {
		t.Error("held although the container has run again")
	}
	if _, _, held := Held("other", oldRun); held {
		t.Error("held a container nobody named")
	}
	// Records are pruned after an hour, and a restore can take longer.
	*c = t0.Add(3 * time.Hour)
	Begin("stop", "other", oldRun)(true)
	if _, going, held := Held("app", oldRun); !going || !held {
		t.Error("the hold did not outlast the records")
	}
	// A pid is used again some day.
	*c = t0.Add(25 * time.Hour)
	if _, going, held := Held("app", oldRun); going || !held {
		t.Error("a hold of yesterday still counts as going")
	}
	Release("app")
	if _, _, held := Held("app", oldRun); held {
		t.Error("held after its release")
	}

	// A job that was killed still holds, but nobody will start the container.
	*c = t0
	if err := write(filepath.Join(dir, "hold-app.json"), hold{By: "restore", Pid: 1 << 30, Run: oldRun, At: t0}); err != nil {
		t.Fatal(err)
	}
	if _, going, held := Held("app", oldRun); going || !held {
		t.Errorf("going %v, held %v for a job that is gone", going, held)
	}

	Hold("../escape", "restore", oldRun)
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape.json")); err == nil {
		t.Error("wrote outside its folder")
	}
}

// An update makes a new container and tries it, so its runs are not known before.
func TestAHoldWithNoRunIsAboutTheName(t *testing.T) {
	dir := useTempDir(t)
	clock(t, t0)
	died := t0.Add(time.Second)
	if _, ok := ClaimDeath("app", died, t0, time.Time{}); ok {
		t.Fatal("excused a death with nothing going on")
	}
	Hold("app", "update", time.Time{})
	for _, run := range []time.Time{oldRun, t0, {}} {
		if by, going, held := Held("app", run); by != "update" || !going || !held {
			t.Errorf("run %v: held = %q %v %v", run, by, going, held)
		}
	}
	for range 2 { // a new version may restart more than once
		if by, ok := ClaimDeath("app", died, t0, time.Time{}); !ok || by != "update" {
			t.Errorf("a death on trial = %q %v", by, ok)
		}
	}
	if by, ok := Stopped("app", t0, died); !ok || by != "update" {
		t.Errorf("stopped = %q %v", by, ok)
	}

	Release("app")
	if _, ok := ClaimDeath("app", died, t0, time.Time{}); ok {
		t.Error("excused a crash after the update")
	}

	// Nobody is trying anything any more once the update is gone.
	if err := write(filepath.Join(dir, "hold-app.json"), hold{By: "update", Pid: 1 << 30, At: t0}); err != nil {
		t.Fatal(err)
	}
	if _, _, held := Held("app", time.Time{}); held {
		t.Error("held for an update that was killed")
	}
	if _, ok := ClaimDeath("app", died, t0, time.Time{}); ok {
		t.Error("excused a crash after the update was killed")
	}
}

func TestAPauseIsKnownUntilItIsReleased(t *testing.T) {
	useTempDir(t)
	Hold("stopped", "restore", oldRun)
	note, _ := HoldPaused("app", "backup", oldRun)
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("the note %q: %v", note, err)
	}
	if by, going, held := Held("app", oldRun); by != "backup" || !going || !held {
		t.Errorf("held = %q %v %v", by, going, held)
	}
	got := Pauses()
	if len(got) != 1 || got[0].Confirmed || got[0].Container != "app" || got[0].By != "backup" || !got[0].Run.Equal(oldRun) || !got[0].Going {
		t.Errorf("pauses = %+v, want app alone: a stopped container is not paused", got)
	}

	ConfirmPaused("app")
	if got := Pauses(); len(got) != 1 || !got[0].Confirmed || !got[0].Going {
		t.Errorf("pauses = %+v, want app confirmed", got)
	}

	// Whoever lists the containers may do so just before the pause ends, or just
	// before it begins.
	if during := PausedDuring(func() { Release("app") }); !during["app"] {
		t.Error("a pause that ended meanwhile was missed")
	}
	if during := PausedDuring(func() { HoldPaused("app", "backup", oldRun) }); !during["app"] {
		t.Error("a pause that began meanwhile was missed")
	}

	GiveUp("app")
	if got := Pauses(); len(got) != 1 || got[0].Going {
		t.Errorf("pauses = %+v, want one that nobody ends", got)
	}
	if during := PausedDuring(func() {}); during["app"] {
		t.Error("a container that stays paused counts as running")
	}
}

// homebutler is process 1 in a container, before and after it was killed.
func TestAHoldOfAnEarlierProcessWithTheSamePidIsNotGoing(t *testing.T) {
	useTempDir(t)
	Hold("app", "restore", oldRun)
	mine.Delete("app")
	if _, going, held := Held("app", oldRun); going || !held {
		t.Errorf("going %v, held %v, want a hold that nobody ends", going, held)
	}
}

func TestAPauseIsGoingForAsLongAsItsJobHasTheLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("goes by the pid there")
	}
	useTempDir(t)
	c := clock(t, t0)
	note, _ := HoldPaused("app", "backup", oldRun)
	*c = t0.Add(48 * time.Hour)
	if got := Pauses(); len(got) != 1 || !got[0].Going {
		t.Errorf("pauses = %+v, want one that is going, however long it takes", got)
	}
	// The job is killed, and another process gets its pid.
	*c = t0
	unlockPause(note)
	if got := Pauses(); len(got) != 1 || got[0].Going {
		t.Errorf("pauses = %+v, want one that nobody ends", got)
	}
}

func TestOnlyOneJobHoldsAContainer(t *testing.T) {
	dir := useTempDir(t)
	if _, free := HoldPaused("app", "backup", oldRun); !free {
		t.Fatal("not free at first")
	}
	if note, free := HoldPaused("app", "backup", oldRun); free || note != "" {
		t.Errorf("a second one got it too: %q", note)
	}
	if got := Pauses(); len(got) != 1 || !got[0].Going {
		t.Errorf("pauses = %+v, want the first one's", got)
	}
	GiveUp("app")
	if _, free := HoldPaused("app", "backup", oldRun); !free {
		t.Error("what a job that is gone left keeps the next one out")
	}
	Release("app")
	if _, free := HoldPaused("app", "backup", oldRun); !free {
		t.Error("not free after its release")
	}
	Release("app")
	Hold("app", "restore", oldRun)
	if _, free := HoldPaused("app", "backup", oldRun); free {
		t.Error("took over what a restore is about to stop")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".deliberate-*")); len(left) != 0 {
		t.Errorf("left %q", left)
	}
}
