package deliberate

import (
	"os"
	"path/filepath"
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
