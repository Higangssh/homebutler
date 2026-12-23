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
	if again := w.update(Options{Revert: id}); again.Status != Refused || !strings.Contains(again.Reason, "already") || !strings.Contains(again.Next, res.Kept) || w.boxes[0].Image != oldID {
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
		n, cut := install.UnfinishedUpdate(appName)
		used := !cut || State(n.State) == Reverting
		if used && w.boxes[0].Image == newID {
			w.write("data/new", "written after the kill")
		}
		if cut {
			if res := w.update(Options{Revert: AskRevert}); res.Status != Refused {
				t.Errorf("killed at %d: %+v", at, res)
			}
		}
		opts := Options{}
		if at%2 == 0 {
			opts.Revert = id // asked again
		}
		res := w.update(opts)
		if opts.Revert != "" && res.Status == Refused { // a run between put it off, or it had ended
			opts.Revert = ""
			res = w.update(opts)
		}
		w.settled(t, res)
		back := w.boxes[0].Image == oldID
		switch {
		case opts.Revert != "" && !back, opts.Revert == "" && cut && back == used:
			t.Errorf("killed at %d, in use %v: %+v\n%s", at, used, res, strings.Join(w.log, "\n"))
		case back && cut && (res.Status != RolledBack || !res.Reverted || !strings.Contains(res.Recovered, "Going back")):
			t.Errorf("killed at %d: %+v", at, res)
		case !back: // the app was in use, and what it wrote is for the owner to give up
			if cut && (res.Status != Updated || !strings.Contains(res.Recovered, "Nothing was put back")) {
				t.Errorf("killed at %d: %+v", at, res)
			}
			if data, _ := os.ReadFile(filepath.Join(w.dir, "data", "new")); string(data) != "written after the kill" {
				t.Errorf("killed at %d: what was written since is gone", at)
			}
			if res := w.update(Options{Revert: id}); res.Status != RolledBack {
				t.Errorf("killed at %d, and asked again after that: %+v", at, res)
			}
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
		"data gone":  func(w *world) { w.boxes[0].State.Status = "exited"; os.RemoveAll(filepath.Join(w.dir, "data")) },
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

// The old version is back on its data and cannot start. That one is to be seen
// to, and is not a new question.
func TestARevertThatFailsIsFinishedByEitherCommand(t *testing.T) {
	for _, again := range []bool{false, true} {
		w, id := updated(t)
		w.noPort = true
		if res := w.update(Options{Revert: id}); res.Status != RollbackFailed {
			t.Fatalf("result = %+v", res)
		}
		if res := w.update(Options{Revert: AskRevert}); res.Status != Refused || !strings.Contains(res.Next, "homebutler update vaultwarden first") {
			t.Errorf("result = %+v", res)
		}
		w.noPort = false
		opts := Options{}
		if again {
			opts.Revert = id
		}
		res := w.update(opts)
		w.settled(t, res)
		if res.Status != RolledBack || !res.Reverted {
			t.Errorf("asked again %v: %+v", again, res)
		}
	}
}

func TestWhatRanIsRejectedToo(t *testing.T) {
	w, id := updated(t)
	w.boxes[0].Image = "sha256:3f0" // pulled by hand since
	w.hub[imgName] = "sha256:3f0"
	if res := w.update(Options{Revert: id}); res.Status != RolledBack {
		t.Fatalf("result = %+v", res)
	}
	if res := w.update(Options{}); res.Status != NotUpdated || !strings.Contains(res.Reason, "went back from") {
		t.Errorf("result = %+v", res)
	}
}

// Cut off before the note says that the app was stopped.
func reverting(t *testing.T) (w *world, id string) {
	t.Helper()
	w, id = updated(t)
	func() {
		defer func() { _ = recover() }()
		w.update(Options{Revert: id, Step: func(State) { panic(killed{}) }})
	}()
	if n, _ := install.UnfinishedUpdate(appName); State(n.State) != Reverting {
		t.Fatalf("cut off while %q", n.State)
	}
	w.write("data/new", "written after")
	return w, id
}

func TestGoingBackThatWasCutOffEarlyLeavesAWorkingApp(t *testing.T) {
	for name, c := range map[string]struct {
		since func(w *world, id string)
		says  string
	}{
		"in use":           {func(*world, string) {}, "--revert"},
		"down since":       {func(w *world, _ string) { w.boxes[0].State.Status = "exited" }, "--revert"},
		"the copy is gone": {func(w *world, id string) { os.RemoveAll(filepath.Join(w.dir, ".update", id, snapshotDir)) }, "is gone"},
	} {
		w, id := reverting(t)
		c.since(w, id)
		w.log = nil
		res := w.update(Options{})
		w.settled(t, res)
		data, _ := os.ReadFile(filepath.Join(w.dir, "data", "new"))
		if res.Status != Updated || res.Running != New || !strings.Contains(res.Recovered, c.says) || string(data) != "written after" || strings.Contains(strings.Join(w.log, "\n"), "compose stop") {
			t.Errorf("%s: %+v, %q\n%s", name, res, data, strings.Join(w.log, "\n"))
		}
	}
}

// The new version does not answer: homebutler leaves it, and either way back
// that it was told of works.
func TestGoingBackThatWasCutOffEarlyFromAnAppThatFails(t *testing.T) {
	for _, undo := range []bool{false, true} {
		w, id := reverting(t)
		w.broken = "silent"
		res := w.update(Options{})
		if res.Status != Refused || !strings.Contains(res.Next, "--revert "+id) {
			t.Errorf("result = %+v", res)
		}
		opts := Options{Revert: id}
		if undo {
			opts = Options{Undo: true}
		}
		res = w.update(opts)
		w.settled(t, res)
		if res.Status != RolledBack || !res.Reverted || res.Interrupted || !strings.Contains(res.Next, "--retry") {
			t.Errorf("undo %v: %+v", undo, res)
		}
	}
}

// Asked for, and impossible: that is no success, and no reason to stop the app.
func TestGoingBackAgainWithoutTheCopyIsRefused(t *testing.T) {
	for _, undo := range []bool{false, true} {
		w, id := reverting(t)
		os.RemoveAll(filepath.Join(w.dir, ".update", id, snapshotDir))
		opts := Options{Revert: id}
		if undo {
			opts = Options{Undo: true}
		}
		w.log = nil
		res := w.update(opts)
		w.settled(t, res)
		if res.Status != Refused || res.Running != New || !strings.Contains(res.Reason, "gone") || res.Snapshot != "" || slices.Contains(w.log, "compose stop") {
			t.Errorf("undo %v: %+v", undo, res)
		}
	}
}

// Somebody started the old version themselves. The copy is still theirs.
func TestThePlainRunKeepsTheCopyWhenTheOldVersionWasStartedByHand(t *testing.T) {
	w, id := reverting(t)
	w.write("data/db", "v1 again") // it runs on what is there
	w.boxes[0].Image, w.images[imgName] = oldID, oldID
	res := w.update(Options{})
	copied, _ := os.ReadFile(filepath.Join(w.dir, ".update", id, snapshotDir, "data", "db"))
	if res.Status != Updated || res.Running != Old || !strings.Contains(res.Recovered, "by other means") || string(copied) != "v1 rows" || w.db() != "v1 again" {
		t.Errorf("%+v, the copy holds %q", res, copied)
	}
	if res := w.update(Options{Revert: id}); res.Status != Refused || !strings.Contains(res.Reason, "already runs") {
		t.Errorf("result = %+v", res)
	}
}
