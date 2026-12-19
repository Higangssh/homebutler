package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/config"
)

func latestDrill(t *testing.T, srv *Server) latestDrillResponse {
	t.Helper()
	w := do(t, srv, "GET", "/api/backup/drills/latest", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/backup/drills/latest = %d: %s", w.Code, w.Body.String())
	}
	var out latestDrillResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v: %s", err, w.Body.String())
	}
	return out
}

// The record a drill leaves is what the tab shows, whichever way the drill
// was run. Never having drilled is the state every install starts in, and is
// an answer: latest is null, not an error.
func TestLatestDrillReadsTheRecordADrillLeaves(t *testing.T) {
	dir := t.TempDir()
	srv := New(&config.Config{Backup: config.BackupConfig{Dir: dir}}, "127.0.0.1", 8080)
	srv.SetToken("test-token")

	if got := latestDrill(t, srv); got.Latest != nil {
		t.Fatalf("no drill has run, got %+v", got.Latest)
	}

	for _, rec := range []backup.DrillRecord{
		{App: "gitea", Archive: dir + "/a.tar.gz", Passed: true, At: "2026-12-18T03:00:00Z"},
		{App: "vaultwarden", Archive: dir + "/b.tar.gz", Passed: false, At: "2026-12-19T03:00:00Z"},
	} {
		if err := backup.SaveDrillRecord(dir, rec, backup.DefaultDrillKeep); err != nil {
			t.Fatal(err)
		}
	}

	got := latestDrill(t, srv).Latest
	if got == nil || got.App != "vaultwarden" || got.Passed || got.At != "2026-12-19T03:00:00Z" || got.Archive != dir+"/b.tar.gz" {
		t.Fatalf("latest = %+v, want the vaultwarden failure from the 19th", got)
	}
}

// The demo has a drill on record before anyone presses anything, and a drill
// run from the dashboard replaces it, the way a real one writes a newer record.
func TestDemoLatestDrillFollowsADrill(t *testing.T) {
	srv := New(&config.Config{}, "127.0.0.1", 8080, true)
	srv.SetToken("test-token")

	before := latestDrill(t, srv).Latest
	if before == nil || before.App == "" {
		t.Fatalf("demo should start with a drill on record, got %+v", before)
	}

	if w := do(t, srv, "POST", "/api/backup/drill", `{"app":"uptime-kuma"}`); w.Code != http.StatusOK {
		t.Fatalf("drill = %d: %s", w.Code, w.Body.String())
	}
	after := latestDrill(t, srv).Latest
	if after == nil || after.App != "uptime-kuma" || !after.Passed || after.At < before.At {
		t.Fatalf("after a drill, latest = %+v (before %+v)", after, before)
	}
}

// A mangled timestamp sorts first as text; it must not become "the latest
// drill", dated nowhere.
func TestLatestDrillSkipsARecordWithNoTime(t *testing.T) {
	dir := t.TempDir()
	srv := New(&config.Config{Backup: config.BackupConfig{Dir: dir}}, "127.0.0.1", 8080)
	srv.SetToken("test-token")
	for _, rec := range []backup.DrillRecord{
		{App: "good", Archive: "a", Passed: true, At: "2026-12-18T03:00:00Z"},
		{App: "junk", Archive: "b", Passed: true, At: "zzz-not-a-time"},
	} {
		if err := backup.SaveDrillRecord(dir, rec, backup.DefaultDrillKeep); err != nil {
			t.Fatal(err)
		}
	}
	if got := latestDrill(t, srv).Latest; got == nil || got.App != "good" {
		t.Fatalf("latest = %+v, want the record with a real time", got)
	}
}

// The route answers the way doctor judges: each app's own latest record, so an
// app that failed is there even when another passed after it.
func TestLatestDrillCarriesEachAppsVerdict(t *testing.T) {
	dir := t.TempDir()
	srv := New(&config.Config{Backup: config.BackupConfig{Dir: dir}}, "127.0.0.1", 8080)
	srv.SetToken("test-token")
	for _, rec := range []backup.DrillRecord{
		{App: "gitea", Archive: "a", Passed: false, At: "2026-12-19T03:00:00Z"},
		{App: "uptime-kuma", Archive: "a", Passed: true, At: "2026-12-19T03:01:00Z"},
	} {
		if err := backup.SaveDrillRecord(dir, rec, backup.DefaultDrillKeep); err != nil {
			t.Fatal(err)
		}
	}
	got := latestDrill(t, srv)
	if got.Latest == nil || got.Latest.App != "uptime-kuma" {
		t.Fatalf("latest = %+v, want the newest record", got.Latest)
	}
	if len(got.Apps) != 2 || got.Apps[1].App != "gitea" || got.Apps[1].Passed {
		t.Fatalf("apps = %+v, want gitea's failure beside uptime-kuma's pass", got.Apps)
	}
}

// The route reads this machine only. Answering for it while the caller named
// another server would be a wrong answer that looks right.
func TestLatestDrillRefusesAnotherServer(t *testing.T) {
	for _, demo := range []bool{false, true} {
		srv := New(&config.Config{Backup: config.BackupConfig{Dir: t.TempDir()}}, "127.0.0.1", 8080, demo)
		srv.SetToken("test-token")
		w := do(t, srv, "GET", "/api/backup/drills/latest?server=nas", "")
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "this machine only") {
			t.Fatalf("demo=%v: got %d %s, want 400 saying it reads this machine only", demo, w.Code, w.Body.String())
		}
	}
}

// Only one backup create, drill or restore at a time. The page's own busy
// state does not cover a second tab, a reload or an API caller.
func TestOneBackupJobAtATime(t *testing.T) {
	srv := New(&config.Config{}, "127.0.0.1", 8080)
	started := make(chan struct{})
	release := make(chan struct{})
	slow := srv.oneBackupJob("a backup", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	})
	other := srv.oneBackupJob("a restore", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	done := make(chan int)
	go func() {
		w := httptest.NewRecorder()
		slow(w, httptest.NewRequest("POST", "/api/backup", nil))
		done <- w.Code
	}()
	<-started

	w := httptest.NewRecorder()
	other(w, httptest.NewRequest("POST", "/api/backup/restore", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "a backup is already running") {
		t.Fatalf("second job got %d %s, want 409 naming the running backup", w.Code, w.Body.String())
	}

	close(release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("first job = %d", code)
	}
	w = httptest.NewRecorder()
	other(w, httptest.NewRequest("POST", "/api/backup/restore", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("after the first finished, got %d, want the restore to run", w.Code)
	}
}

// Every backup route that changes something goes through the guard, in both
// modes: a guard on two of three would let the third run under the others.
func TestBackupWritesShareOneGuard(t *testing.T) {
	for _, demo := range []bool{false, true} {
		srv := New(&config.Config{}, "127.0.0.1", 8080, demo)
		srv.SetToken("test-token")
		srv.backupJob = "a drill"
		for _, path := range []string{"/api/backup", "/api/backup/drill", "/api/backup/restore"} {
			w := do(t, srv, "POST", path, `{"archive":"x","confirm_name":"x"}`)
			if w.Code != http.StatusConflict {
				t.Errorf("demo=%v POST %s = %d, want 409 while a drill runs", demo, path, w.Code)
			}
		}
	}
}

// A job started from the CLI, cron or an agent holds the backup folder's lock,
// which this server's own guard cannot see. Refused by the lock, the answer
// is the same 409, not a 500.
func TestABusyFolderIsA409(t *testing.T) {
	w := httptest.NewRecorder()
	backupFailed(w, &backup.BusyError{Holder: "a backup (pid 42, since now)"})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "a backup (pid 42") {
		t.Fatalf("got %d %s, want 409 naming the holder", w.Code, w.Body.String())
	}
}
