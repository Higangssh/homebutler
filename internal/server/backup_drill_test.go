package server

import (
	"encoding/json"
	"net/http"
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
