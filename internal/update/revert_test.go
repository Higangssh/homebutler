package update

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/install"
)

// updated is an app after an update that worked, used since.
func updated(t *testing.T) (w *world, id string) {
	t.Helper()
	w = newWorld(t, "")
	res := w.update(Options{})
	if res.Status != Updated {
		t.Fatalf("result = %+v", res)
	}
	w.write("data/new", "written since")
	w.log = nil
	return w, filepath.Base(filepath.Dir(res.Snapshot))
}

func TestGoingBackFromAnUpdateThatWorked(t *testing.T) {
	w, id := updated(t)
	if res := w.update(Options{}); res.Status != Unchanged { // it writes a note of its own
		t.Fatalf("result = %+v", res)
	}

	// Without the name, and with another, it only says what it would do.
	for _, name := range []string{AskRevert, "20200101-000000.000"} {
		w.log = nil
		began := false
		res := w.update(Options{Revert: name, Begin: func() { began = true }})
		if res.Status != Refused || !strings.Contains(res.Next, "--revert "+id) || !strings.Contains(res.Reason, "not in the app any more") || res.Running != New || began || res.Reverted {
			t.Errorf("%s: %+v", name, res)
		}
		if log := strings.Join(w.log, "\n"); strings.Contains(log, "stop") || strings.Contains(log, "[") {
			t.Errorf("it did something:\n%s", log)
		}
	}

	began := false
	res := w.update(Options{Revert: id, Begin: func() { began = true }})
	w.settled(t, res)
	if res.Status != RolledBack || !res.Reverted || res.Running != Old || !answers(res) || !began || !strings.Contains(res.Next, "--retry") {
		t.Errorf("result = %+v", res)
	}
	if data, _ := os.ReadFile(filepath.Join(res.Kept, "data", "new")); string(data) != "written since" {
		t.Errorf("what was written since is not in %q", res.Kept)
	}
	if res.DownSeconds < 1 || res.DownSeconds > 5 || !res.FailedAt.After(res.SnapshotAt) {
		t.Errorf("away for %d s, lost %v to %v", res.DownSeconds, res.SnapshotAt, res.FailedAt)
	}
	if again := w.update(Options{Revert: id}); again.Status != Refused || w.boxes[0].Image != oldID {
		t.Errorf("a second time: %+v", again)
	}
}

func TestAVersionTheOwnerWentBackFromIsNotBroughtAgain(t *testing.T) {
	w, id := updated(t)
	w.update(Options{Revert: id})
	run := w.boxes[0].State.StartedAt

	if res := w.update(Options{DryRun: true}); res.Status != Refused || !strings.Contains(res.Reason, "went back from") || !strings.Contains(res.Next, "--retry") {
		t.Errorf("a dry run says %+v", res)
	}
	for range 2 { // the note of the first refusal carries it on
		res := w.update(Options{})
		w.settled(t, res)
		if res.Status != NotUpdated || !strings.Contains(res.Next, "--retry") || !w.boxes[0].State.StartedAt.Equal(run) {
			t.Errorf("result = %+v", res)
		}
	}

	// Another release is no matter of that.
	other := *w
	w.hub[imgName] = "sha256:3f0"
	if res := w.update(Options{DryRun: true}); res.Status != Available {
		t.Errorf("another release: %+v", res)
	}
	w.hub = other.hub
	w.hub[imgName] = newID
	if res := w.update(Options{Retry: true}); res.Status != Updated {
		t.Errorf("asked to try it again: %+v", res)
	}
	if r := w.note(t); len(r.Rejected) != 0 {
		t.Errorf("still rejected after it worked: %+v", r.Rejected)
	}
}

func (w *world) note(t *testing.T) record {
	t.Helper()
	e := &engine{app: appName, dir: w.dir}
	r, err := e.readRecord()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Killed at every docker command and at every state of going back.
func TestAKilledRevertIsFinishedByTheNextRun(t *testing.T) {
	for at := 1; ; at++ {
		w, id := updated(t)
		if !w.updateKilled(at, Options{Revert: id}) {
			if at < 20 {
				t.Fatalf("going back takes only %d steps", at)
			}
			return
		}
		if at%3 == 0 {
			w.updateKilled(at*7%17+1, Options{})
		}
		_, cut := install.UnfinishedUpdate(appName)
		if cut {
			if res := w.update(Options{Revert: id}); res.Status != Refused {
				t.Errorf("killed at %d: a second --revert says %+v", at, res)
			}
		}
		res := w.update(Options{})
		w.settled(t, res)
		// Killed before anything was written down, it is as if it was not asked.
		if back := w.boxes[0].Image == oldID; cut && (!back || res.Status != RolledBack || !res.Reverted) || !back && res.Status != Unchanged {
			t.Errorf("killed at %d: %+v\n%s", at, res, strings.Join(w.log, "\n"))
		}
		if since, _ := filepath.Glob(filepath.Join(w.dir, ".update", "*", failedDir, "data", "new")); w.boxes[0].Image == oldID && len(since) != 1 {
			t.Errorf("killed at %d: what was written since is in %v", at, since)
		}
		if t.Failed() {
			return
		}
	}
}

func TestWhatCannotGoBackIsLeftAsItIs(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *world, id string)
		says   string
	}{
		"the copy is gone":      {func(w *world, id string) { os.RemoveAll(filepath.Join(w.dir, ".update", id, snapshotDir)) }, "is gone"},
		"gone back by hand":     {func(w *world, _ string) { w.boxes[0].Image = oldID }, "already runs"},
		"another image":         {func(w *world, _ string) { w.image = "vaultwarden/server:testing" }, "other images"},
		"another user of it":    {func(w *world, _ string) { w.others = append(w.others, sharing(w)) }, "uses its data too"},
		"no old image anywhere": {func(w *world, _ string) { w.pruneAll(); w.pull = func() error { return errors.New("no route") } }, "no route"},
		"the copy is a link": {func(w *world, id string) {
			snap := filepath.Join(w.dir, ".update", id, snapshotDir)
			os.RemoveAll(snap)
			_ = os.Symlink(w.t.TempDir(), snap)
		}, "not a folder"},
		"a note with something else in it": {func(w *world, _ string) {
			p := filepath.Join(w.dir, ".update", install.UpdateNoteName)
			data, _ := os.ReadFile(p)
			w.update(Options{})
			now, _ := os.ReadFile(p)
			if string(now) == string(data) {
				w.t.Error("the note is the same")
			}
			_ = os.WriteFile(p, []byte(strings.Replace(string(now), `"units": [`, `"units": ["../x",`, 1)), 0o600)
		}, "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			w, id := updated(t)
			c.change(w, id)
			w.log = nil
			res := w.update(Options{Revert: id})
			if res.Status != Refused || !strings.Contains(res.Reason, c.says) || res.Next == "" {
				t.Errorf("result = %+v", res)
			}
			if !w.boxes[0].running() || !strings.HasPrefix(w.db(), "v2") || slices.Contains(w.log, "compose stop") {
				t.Errorf("the app was touched: %v", w.log)
			}
		})
	}

	// Nothing was ever updated.
	w := newWorld(t, "")
	if res := w.update(Options{Revert: AskRevert}); res.Status != Refused || !strings.Contains(res.Reason, "no note") {
		t.Errorf("result = %+v", res)
	}
}

func sharing(w *world) *container {
	c := &container{ID: strings.Repeat("f", 64), Name: "backup-tool"}
	c.State.Status = "running"
	c.Mounts = []mount{{Type: "bind", Source: filepath.Join(w.dir, "data"), Destination: "/x", RW: true}}
	return c
}

// An app that does not work any more is the reason to go back.
func TestAnAppThatIsDownGoesBack(t *testing.T) {
	for name, down := range map[string]func(w *world){
		"exited":     func(w *world) { w.boxes[0].State.Status = "exited" },
		"taken down": func(w *world) { w.boxes = nil },
		"pruned":     func(w *world) { w.pruneAll() },
	} {
		t.Run(name, func(t *testing.T) {
			w, id := updated(t)
			down(w)
			res := w.update(Options{Revert: id})
			w.settled(t, res)
			if res.Status != RolledBack || !res.Reverted || res.Running != Old {
				t.Errorf("result = %+v", res)
			}
		})
	}
}
