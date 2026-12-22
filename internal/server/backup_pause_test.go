package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/testhome"
)

func TestBackupPausesUnlessToldNotTo(t *testing.T) {
	pauses := testhome.OneAppDocker(t)
	off := false
	for _, tc := range []struct {
		pause *bool
		body  string
		want  string
	}{
		{nil, `{}`, "pause c1, unpause c1"},
		{nil, `{"no_pause":true}`, ""},
		{&off, `{}`, ""},
	} {
		srv := New(&config.Config{BackupDir: t.TempDir(), Backup: config.BackupConfig{Pause: tc.pause}}, "127.0.0.1", 8080)
		srv.SetToken("test-token")
		w := do(t, srv, "POST", "/api/backup", tc.body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.body, w.Code, w.Body)
		}
		if got := pauses(); got != tc.want {
			t.Errorf("%s: docker was told %q, want %q", tc.body, got, tc.want)
		}
		if told := strings.Contains(w.Body.String(), `"paused":[{"container":"app-web-1","seconds":`); told != (tc.want != "") {
			t.Errorf("%s: answered %s", tc.body, w.Body)
		}
	}
}
