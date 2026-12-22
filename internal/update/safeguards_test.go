package update

import (
	"context"
	"errors"
	"fmt"
	"os"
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

func TestNothingNewerRunsTheNewest(t *testing.T) {
	w := newWorld(t, "")
	w.hub[imgName] = oldID
	for _, dry := range []bool{true, false} {
		if res := w.update(Options{DryRun: dry}); res.Status != Unchanged || res.Running != New {
			t.Errorf("dry run %v: %+v", dry, res)
		}
	}
}

// A note is a file in the app's folder, and its words are paths and images.
func TestANoteThatNamesOtherThingsIsNotActedOn(t *testing.T) {
	const id = "20260101-000000.000"
	service := `{"name":"vaultwarden","image":"vaultwarden/server:latest","container":"vaultwarden","old_image":"sha256:01d"}`
	note := func(state, id, units, services string) string {
		return fmt.Sprintf(`{"state":%q,"finished":false,"id":%q,"switched":true,"units":[%s],"services":[%s]}`, state, id, units, services)
	}
	for name, text := range map[string]string{
		"a folder outside":   note("rolling_back", id, `"../../victim"`, service),
		"the folder above":   note("rolling_back", id, `".."`, service),
		"homebutler's own":   note("rolling_back", id, `".update"`, service),
		"the app as an id":   note("snapshotting", "..", `"data"`, service),
		"an unknown state":   note("sideways", id, `"data"`, service),
		"an option as image": note("prepared", id, `"data"`, strings.Replace(service, "sha256:01d", "--help", 1)),
		"an option as name":  note("prepared", id, `"data"`, strings.Replace(service, `"image":"`, `"image":"-`, 1)),
		"a path as service":  note("prepared", id, `"data"`, strings.Replace(service, `"name":"`, `"name":"../`, 1)),
	} {
		w := newWorld(t, "")
		victim := filepath.Join(w.dir, "..", "..", "victim")
		w.write("../../victim/precious", "mine")
		w.write("snapshot/precious", "mine") // what .update/../snapshot is
		w.write(".update/"+id+"/snapshot/data/db", "planted")
		w.write(".update/victim/precious", "planted")
		w.write(".update/state.json", text)
		res := w.update(Options{})
		if res.Status != Refused || !strings.Contains(res.Next, "move that file away") {
			t.Errorf("%s: %+v", name, res)
		}
		for _, p := range []string{filepath.Join(victim, "precious"), filepath.Join(w.dir, "snapshot", "precious")} {
			if data, _ := os.ReadFile(p); string(data) != "mine" {
				t.Errorf("%s: %s holds %q", name, p, data)
			}
		}
		if len(w.boxes) != 1 || !w.boxes[0].running() || len(w.log) > 0 {
			t.Errorf("%s: docker was asked for something: %v", name, w.log)
		}
	}
	w := newWorld(t, "")
	w.write(".update/state.json", note("prepared", id, `"data"`, service))
	if res := w.update(Options{}); res.Status != NotUpdated {
		t.Errorf("the note these are made from: %+v", res)
	}
}

func TestTheUpdatesFolderIsNotALink(t *testing.T) {
	const id = "20260101-000000.000"
	for _, at := range []string{".update", ".update/" + id, ".update/" + id + "/snapshot"} {
		w := newWorld(t, "")
		elsewhere := t.TempDir()
		precious := filepath.Join(elsewhere, "old", "snapshot", "f")
		note := `{"state":"rolling_back","switched":true,"id":"` + id + `","units":["data"],"services":[{"name":"vaultwarden","image":"a/b","container":"vaultwarden","old_image":"01d"}]}`
		if at != ".update" {
			w.write(".update/state.json", note)
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(precious), 0o755), os.WriteFile(precious, nil, 0o644),
			os.MkdirAll(filepath.Dir(filepath.Join(w.dir, at)), 0o755), os.Symlink(elsewhere, filepath.Join(w.dir, at))); err != nil {
			t.Fatal(err)
		}
		if res := w.update(Options{}); res.Status != Refused || res.Next == "" {
			t.Errorf("%s: %+v", at, res)
		}
		if left, _ := os.ReadDir(elsewhere); len(left) != 1 || !exists(precious) {
			t.Errorf("%s: the folder it leads to was changed: %v", at, left)
		}
	}
	// Nor is a file of the update's own written through one.
	w := newWorld(t, "exits")
	victim := filepath.Join(t.TempDir(), "f")
	w.write(".update/x", "")
	if err := errors.Join(os.WriteFile(victim, []byte("mine"), 0o644), os.Symlink(victim, filepath.Join(w.dir, ".update", "reserve")),
		os.Symlink(victim, filepath.Join(w.dir, ".update", "state.json.tmp"))); err != nil {
		t.Fatal(err)
	}
	w.settled(t, w.update(Options{}))
	if data, _ := os.ReadFile(victim); string(data) != "mine" {
		t.Errorf("a file elsewhere was written to: %d bytes", len(data))
	}
}

// Without root on Linux the files are seen to in a container. A dry run does so
// too, and may be running beside an update.
func TestMeasuringCannotWrite(t *testing.T) {
	e := &engine{app: "gitea", dir: "/apps/gitea"}
	name, folder := e.helperMount(opMeasure)
	if !strings.HasSuffix(folder, ":ro") || name == e.helperName() {
		t.Errorf("measures in %s with %s", name, folder)
	}
	if name, folder = e.helperMount(opCopy); folder != "/apps/gitea:/app" || name != e.helperName() {
		t.Errorf("copies in %s with %s", name, folder)
	}
}
