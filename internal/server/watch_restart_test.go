package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/service"
)

// fakeWatch answers for the supervisor.
func fakeWatch(t *testing.T, installed bool, st service.State) {
	t.Helper()
	orig := watchStarted
	t.Cleanup(func() { watchStarted = orig })
	watchStarted = func() (bool, string, service.State) {
		return installed, "/home/x/.config/systemd/user/dev.homebutler.watch.service", st
	}
}

// runningSince is a service the supervisor reports started at since, to the
// microsecond.
func runningSince(t *testing.T, since time.Time) {
	t.Helper()
	fakeWatch(t, true, service.State{Running: true, Since: since, Precise: true, Known: true})
}

// startedNow is a watch service that started after everything so far.
func startedNow(t *testing.T) {
	t.Helper()
	time.Sleep(2 * time.Millisecond) // past the file's own change time
	runningSince(t, time.Now())
	time.Sleep(2 * time.Millisecond) // and anything after it is after this
}

// xdgServer is a writable serve whose file is the one the watch unit reads:
// ~/.config/homebutler/config.yaml under a temporary HOME.
func xdgServer(t *testing.T) (*Server, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config", "homebutler", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(testConfigFile), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, "127.0.0.1", 8080)
	srv.SetToken("test-token")
	return srv, path
}

func restartPendingOf(t *testing.T, srv *Server) any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(do(t, srv, "GET", "/api/config", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	v, ok := body["restart_pending"]
	if !ok {
		t.Fatal("GET /api/config has no restart_pending field; it should be there, null when unknown")
	}
	return v
}

func save(t *testing.T, srv *Server, route, fields string) {
	t.Helper()
	body := fmt.Sprintf(`{"revision":%q,%s}`, currentRevision(t, srv), fields)
	if w := do(t, srv, "PUT", "/api/config/"+route, body); w.Code != 200 {
		t.Fatalf("%s save: %d %s", route, w.Code, w.Body)
	}
}

const (
	addWake    = `"targets":[{"name":"pc","mac":"AA:BB:CC:DD:EE:FF"}]`
	removeWake = `"targets":[{"name":"pc","remove":true}]`
	changeCPU  = `"cpu":70`
)

func TestAnEditAfterTheServiceStartedIsPending(t *testing.T) {
	srv, path := xdgServer(t)
	startedNow(t)
	if got := restartPendingOf(t, srv); got != false {
		t.Fatalf("file unchanged since watch started: restart_pending = %v, want false", got)
	}

	// An edit serve did not make says nothing about what it changed.
	if err := os.WriteFile(path, []byte(testConfigFile+"# edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("file edited after watch started: restart_pending = %v, want true", got)
	}
}

// cp -p, rsync -a, scp -p, tar and Syncthing put a file in place with its old
// modification time. The status-change time is what moves.
func TestAFileReplacedWithAnOldModificationTimeIsPending(t *testing.T) {
	srv, path := xdgServer(t)
	startedNow(t)

	if err := os.WriteFile(path, []byte(testConfigFile+"# copied in\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("file replaced with a two-day-old mtime: restart_pending = %v, want true", got)
	}
}

// doctor tells people to chmod 600 the file. That changes no content watch
// reads, so it must not read as pending once change times are looked at.
func TestAChmodOfWhatServeWroteIsNotPending(t *testing.T) {
	srv, path := xdgServer(t)
	save(t, srv, "wake", addWake)
	startedNow(t)

	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := restartPendingOf(t, srv); got != false {
		t.Errorf("chmod after watch started: restart_pending = %v, want false", got)
	}
}

// Content serve wrote, edited away and put back is a change: watch was
// restarted onto the edit and is not running what the file holds now.
func TestARevertedOutsideEditIsPending(t *testing.T) {
	srv, path := xdgServer(t)
	save(t, srv, "alerts", changeCPU)
	startedNow(t) // watch runs serve's save
	ours, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, append(append([]byte{}, ours...), "# edited\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := restartPendingOf(t, srv); got != true {
		t.Fatalf("outside edit: restart_pending = %v, want true", got)
	}
	startedNow(t) // watch now runs the edit
	if got := restartPendingOf(t, srv); got != false {
		t.Fatalf("after restarting onto the edit: restart_pending = %v, want false", got)
	}

	// Put back as cp or sed -i would: serve's content, a new modification time.
	if err := os.WriteFile(path, ours, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("serve's content put back after watch restarted onto an edit: restart_pending = %v, want true", got)
	}
}

// Once serve has seen an outside change, a chmod, hard link or extended
// attribute afterwards moves only the status-change time, and does not make
// the change newer than the restart that picked it up.
func TestAChmodAfterAnOutsideEditDoesNotMoveIt(t *testing.T) {
	srv, path := xdgServer(t)
	if err := os.WriteFile(path, []byte(testConfigFile+"# edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	startedNow(t)
	if got := restartPendingOf(t, srv); got != false {
		t.Fatalf("edit before watch started: restart_pending = %v, want false", got)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if got := restartPendingOf(t, srv); got != false {
		t.Errorf("chmod and a hard link after watch started: restart_pending = %v, want false", got)
	}
}

// The case the per-save record exists for: a wake target needs nothing
// restarted, and changing the file is not a reason to say otherwise.
func TestASaveThatNeedsNoRestartIsNotPending(t *testing.T) {
	srv, _ := xdgServer(t)
	startedNow(t)

	save(t, srv, "wake", addWake)
	if got := restartPendingOf(t, srv); got != false {
		t.Errorf("after a wake save: restart_pending = %v, want false", got)
	}

	save(t, srv, "alerts", changeCPU)
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("after an alerts save: restart_pending = %v, want true", got)
	}

	// A later save that needs no restart does not clear the earlier one.
	save(t, srv, "wake", removeWake)
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("a wake save after an alerts save cleared restart_pending")
	}

	// Restarting watch is what clears it.
	startedNow(t)
	if got := restartPendingOf(t, srv); got != false {
		t.Errorf("after watch restarted: restart_pending = %v, want false", got)
	}
}

// Somebody editing the file between two of serve's saves is counted even
// though serve's own save after it needed no restart.
func TestAnEditBetweenSavesIsNotHiddenByTheNextSave(t *testing.T) {
	srv, path := xdgServer(t)
	save(t, srv, "wake", addWake)
	startedNow(t)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, "# edited\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	save(t, srv, "wake", removeWake)
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("an outside edit before a no-restart save was forgotten: restart_pending = %v", got)
	}
}

// A save in the same second as the start but after it. With microseconds the
// order is known; with whole seconds it is not, and the same second counts as
// pending rather than as picked up.
func TestTheSameSecondAsTheStart(t *testing.T) {
	srv, _ := xdgServer(t)
	save(t, srv, "alerts", changeCPU)
	saved := srv.restarts.changedAt(fileState{}) // what the save recorded

	runningSince(t, saved.Add(time.Microsecond))
	if got := restartPendingOf(t, srv); got != false {
		t.Errorf("started a microsecond after the save: restart_pending = %v, want false", got)
	}
	runningSince(t, saved.Add(-time.Microsecond))
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("started a microsecond before the save: restart_pending = %v, want true", got)
	}

	second := saved.Truncate(time.Second)
	fakeWatch(t, true, service.State{Running: true, Since: second, Known: true})
	if got := restartPendingOf(t, srv); got != true {
		t.Errorf("whole-second start in the save's second: restart_pending = %v, want true", got)
	}
	fakeWatch(t, true, service.State{Running: true, Since: second.Add(time.Second), Known: true})
	if got := restartPendingOf(t, srv); got != false {
		t.Errorf("whole-second start a second after the save: restart_pending = %v, want false", got)
	}
}

func TestRestartPendingIsNullWhenItCannotTell(t *testing.T) {
	for _, c := range []struct {
		name      string
		installed bool
		st        service.State
	}{
		{"no service installed", false, service.State{}},
		{"supervisor could not answer", true, service.State{}},
		{"service stopped", true, service.State{Known: true}},
		{"no start time", true, service.State{Running: true, Known: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := xdgServer(t)
			fakeWatch(t, c.installed, c.st)
			if got := restartPendingOf(t, srv); got != nil {
				t.Errorf("restart_pending = %v, want null", got)
			}
		})
	}

	// A file the watch unit does not read is not the one to compare.
	t.Run("serve reads another file", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		srv, _ := writableServer(t)
		runningSince(t, time.Now().Add(-time.Hour))
		if got := restartPendingOf(t, srv); got != nil {
			t.Errorf("restart_pending = %v for a file watch does not read, want null", got)
		}
	})
}

func TestWatchReportsWhetherTheServiceRunsAndSince(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // WatchDir is under it
	srv := testServer()
	since := time.Date(2026, 12, 19, 8, 0, 0, 123456000, time.FixedZone("KST", 9*3600))

	read := func() map[string]any {
		t.Helper()
		var body struct {
			Service map[string]any `json:"service"`
		}
		w := do(t, srv, "GET", "/api/watch", "")
		if w.Code != 200 {
			t.Fatalf("GET /api/watch: %d %s", w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Service
	}

	runningSince(t, since)
	got := read()
	if got["running"] != true || got["since"] != "2026-12-18T23:00:00.123456Z" {
		t.Errorf("running service: %v", got)
	}

	fakeWatch(t, true, service.State{Known: true})
	got = read()
	if got["running"] != false || got["since"] != nil {
		t.Errorf("stopped service: %v", got)
	}

	fakeWatch(t, false, service.State{})
	got = read()
	for _, key := range []string{"running", "since"} {
		v, ok := got[key]
		if !ok || v != nil {
			t.Errorf("no service: %s = %v (present %v), want null", key, v, ok)
		}
	}
}

// The demo shows no watch service, so it cannot tell, before or after a save
// that needs watch restarted, and the dashboard keeps its own note.
func TestDemoRestartPendingIsNull(t *testing.T) {
	srv := New(&config.Config{}, "127.0.0.1", 8080, true)
	srv.SetToken("test-token")

	if got := restartPendingOf(t, srv); got != nil {
		t.Fatalf("fresh demo: restart_pending = %v, want null", got)
	}
	body := fmt.Sprintf(`{"revision":%q,%s}`, demoRevision, changeCPU)
	if w := do(t, srv, "PUT", "/api/config/alerts", body); w.Code != 200 {
		t.Fatalf("demo alerts save: %d %s", w.Code, w.Body)
	}
	if got := restartPendingOf(t, srv); got != nil {
		t.Errorf("after a demo alerts save: restart_pending = %v, want null", got)
	}
}
