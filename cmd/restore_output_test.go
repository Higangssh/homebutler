package cmd

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/backup"
)

// A restore that wrote nothing used to say "Restore complete" and exit 0.
func TestARestoreThatWasRefusedEverythingFails(t *testing.T) {
	refused := []backup.RefusedMount{{Service: "app", Type: "bind", Target: "/srv/app", Reason: "not permitted"}}
	one := []backup.RestoredMount{{Service: "db", Type: "volume", Target: "db"}}
	cases := []struct {
		name     string
		result   backup.RestoreResult
		headline string
		fails    bool
	}{
		{"all of it", backup.RestoreResult{Status: backup.RestoreComplete, Restored: one}, "Restore complete from: ", false},
		{"a part", backup.RestoreResult{Status: backup.RestorePartial, Restored: one, Refused: refused}, "Partly restored from: ", false},
		{"nothing", backup.RestoreResult{Status: backup.RestoreNone, Refused: refused}, "Nothing was restored from: ", true},
		{"nothing to restore", backup.RestoreResult{Status: backup.RestoreNone}, "Nothing to restore: ", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := restoreVerdict(&c.result); (err != nil) != c.fails {
				t.Errorf("verdict = %v, want a failure: %v", err, c.fails)
			}
			out := captureOutput(t, &c.result, false)
			if !strings.HasPrefix(out, c.headline) {
				t.Errorf("opens with %q, want %q", strings.SplitN(out, "\n", 2)[0], c.headline)
			}
		})
	}
}

func TestRestoreOutputSaysHowToDeleteWhatWasKept(t *testing.T) {
	out := captureOutput(t, &backup.RestoreResult{
		Status: backup.RestoreComplete, Restored: []backup.RestoredMount{{Target: "db"}},
		Stopped: []string{"app-1"}, Started: []string{"app-1"},
		Kept: []backup.KeptData{
			{Target: "db", Volume: "db.before-restore-1"},
			{Target: "/srv/a b", Path: "/srv/a b.before-restore-0", Earlier: true},
		},
	}, false)
	now, before, ok := strings.Cut(out, "Kept by earlier restores")
	if !ok || !strings.Contains(now, "docker volume rm db.before-restore-1") || !strings.Contains(before, "rm -rf '/srv/a b.before-restore-0'") {
		t.Errorf("output:\n%s", out)
	}
	if !strings.Contains(out, "Stopped for the swap: app-1") {
		t.Errorf("output does not name the container that was stopped:\n%s", out)
	}
}
