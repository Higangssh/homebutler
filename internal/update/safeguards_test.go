package update

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/install"
)

// cutOffWhile is an app whose update was killed as the new version was looked at.
func cutOffWhile(t *testing.T, state State) *world {
	t.Helper()
	for at := 1; at < 200; at++ {
		w := newWorld(t, "")
		if !w.updateKilled(at) {
			break
		}
		if n, cut := install.UnfinishedUpdate(appName); cut && State(n.State) == state {
			return w
		}
	}
	t.Fatalf("it was never killed while %s", state)
	return nil
}

// The new version was used for days after the update was cut off. Then a port was
// taken when the next run came, and all of that left the live data.
func TestAVersionThatMayHaveBeenInUseIsNotUndoneUnasked(t *testing.T) {
	for name, set := range map[string]func(w *world, now bool){
		"cannot start":    func(w *world, bad bool) { w.noPort = bad },
		"does not answer": func(w *world, bad bool) { w.broken = map[bool]string{true: "silent"}[bad] },
	} {
		t.Run(name, func(t *testing.T) {
			w := cutOffWhile(t, Checking)
			w.write("data/new", "a repository made since")
			w.boxes[0].State.Status = "exited"
			set(w, true)
			for range 2 {
				res := w.update(Options{})
				if res.Status != Refused || res.Recovered == "" || !strings.Contains(res.Next, "homebutler update vaultwarden --undo") || res.Kept != "" {
					t.Fatalf("result = %+v", res)
				}
				if !exists(filepath.Join(w.dir, "data", "new")) || w.images[imgName] != newID {
					t.Fatal("it was undone all the same")
				}
				if _, _, held := deliberate.Held(appName, time.Time{}); held {
					t.Error("the container is held by a job that is over")
				}
			}
			set(w, false)
			res := w.update(Options{})
			if res.Status != Updated || !strings.Contains(res.Recovered, "It was finished") || !exists(filepath.Join(w.dir, "data", "new")) {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

func TestUndoIsForAnUpdateThatWasCutOff(t *testing.T) {
	w := cutOffWhile(t, Checking)
	w.write("data/new", "a repository made since")
	res := w.update(Options{Undo: true})
	w.settled(t, res)
	if res.Status != RolledBack || !res.Interrupted || !exists(filepath.Join(res.Kept, "data", "new")) || strings.Contains(res.Next, "another release") {
		t.Errorf("result = %+v", res)
	}
	if res = w.update(Options{Undo: true}); res.Status != Refused || !strings.Contains(res.Reason, "none to undo") {
		t.Errorf("result = %+v", res)
	}
	if _, cut := install.UnfinishedUpdate(appName); cut || w.boxes[0].Image != oldID {
		t.Error("it did something")
	}
}

// One that never ran was used by nobody, and goes on as if it was not cut off.
func TestAVersionThatNeverRanIsTriedByTheNextRun(t *testing.T) {
	w := cutOffWhile(t, Switching)
	if w.boxes[0].Image != oldID {
		t.Fatal("the new version was made already")
	}
	w.broken = "exits"
	res := w.update(Options{})
	w.settled(t, res)
	if res.Status != RolledBack || !strings.Contains(res.Next, "another release") {
		t.Errorf("result = %+v", res)
	}
}

// The old version was started by hand meanwhile and written to, so the snapshot is
// not what the data is any more.
func TestDataTheOldVersionWroteSinceIsNotRolledBackUnasked(t *testing.T) {
	w := cutOffWhile(t, Switching)
	w.boot(w.boxes[0])
	w.write("data/new", "made since")
	w.boxes[0].State.Status = "exited"
	w.broken = "exits"
	if res := w.update(Options{}); res.Status != Refused || !exists(filepath.Join(w.dir, "data", "new")) {
		t.Errorf("result = %+v", res)
	}
}

// What a later run says about an update has to be the first cause: neither an
// interruption nor a port that was taken is the new version's fault.
func TestTheRunThatFinishesARollbackKnowsWhyItBegan(t *testing.T) {
	for name, c := range map[string]struct {
		at          State
		interrupted bool
	}{
		"interrupted":             {Checking, true},
		"the port was taken once": {Switching, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			ctx, cancel := context.WithCancel(context.Background())
			res := Run(ctx, appName, Options{Step: func(s State) {
				if s == c.at {
					w.noPort = true
					if c.interrupted {
						cancel()
					}
				}
			}})
			for range 2 {
				if res.Status != RollbackFailed || res.Running != None {
					t.Fatalf("result = %+v", res)
				}
				res = w.update(Options{})
			}
			w.noPort = false
			res = w.update(Options{})
			w.settled(t, res)
			if res.Status != RolledBack || res.Interrupted != c.interrupted || strings.Contains(res.Next, "another release") || !strings.Contains(res.Next, "homebutler update vaultwarden") {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

// A signal that comes when the copy is done must not start the new version.
func TestAnInterruptedUpdateDoesNotStartTheNewVersion(t *testing.T) {
	w := newWorld(t, "migrates")
	ctx, cancel := context.WithCancel(context.Background())
	res := Run(ctx, appName, Options{Step: func(s State) {
		if s == Switching {
			cancel()
		}
	}})
	w.settled(t, res)
	if res.Status != NotUpdated || !res.Interrupted || w.db() != "v1 rows" {
		t.Errorf("result = %+v", res)
	}
	if slices.ContainsFunc(w.log, func(l string) bool { return strings.HasPrefix(l, "compose up") }) {
		t.Errorf("it was started:\n%s", strings.Join(w.log, "\n"))
	}
}
