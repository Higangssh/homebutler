package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/update"
)

func fakeSince(t *testing.T, s *update.SinceBackup, err error) *[]string {
	t.Helper()
	asked := fakeOutlook(t, nil, nil)
	old := lookBack
	t.Cleanup(func() { lookBack = old })
	lookBack = func(_ context.Context, name, dir string) (*update.SinceBackup, error) {
		if dir == "" {
			t.Error("no backup folder")
		}
		*asked = append(*asked, name)
		return s, err
	}
	return asked
}

var since = update.SinceBackup{
	Project: "paper", Result: update.NothingFound, Archive: "/b/projects/paper/backup_1.tar.gz", BackupAt: "2026-12-23T12:39:00Z",
	Mounted: []string{"volume paper_data"}, Findings: []update.SinceFinding{},
	Services: []update.SinceService{{Name: "web", Container: "paper-web-1", Image: "ghcr.io/paper/web:latest", Change: update.ChangedImage, OldImage: "ghcr.io/paper/web@sha256:aa", RunsSince: "2026-12-23T14:00:00Z"}},
}

func TestSinceBackupIsOnlyACheck(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	asked := fakeSince(t, &since, nil)
	for _, args := range [][]string{{"paper", "--since-backup"}, {"--check", "--since-backup"}, {"paper", "--check", "--since-backup", "--dry-run"}} {
		if _, err := runCheck(t, args...); err == nil {
			t.Errorf("%v was taken", args)
		}
	}
	if len(*asked) != 0 {
		t.Fatalf("asked %v", *asked)
	}
	out, err := runCheckJSON(t, "paper", "--check", "--since-backup")
	var got update.Outlooks
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.Projects == nil || got.SinceBackup == nil || got.SinceBackup.Result != update.NothingFound {
		t.Errorf("%s, %v", out, err)
	}
	fakeSince(t, nil, update.ErrNoProject)
	var exit *ExitError
	if _, err := runCheck(t, "paper", "--check", "--since-backup"); !errors.As(err, &exit) || exit.Code != exitRefused {
		t.Errorf("%v", err)
	}
}

func TestSinceBackupPromisesNothing(t *testing.T) {
	now := time.Date(2026, 12, 23, 14, 39, 0, 0, time.UTC)
	shows := func(s update.SinceBackup, want, not []string) {
		t.Helper()
		text := sinceText(s, now)
		if strings.Contains(text, "✅") {
			t.Errorf("a green mark:\n%s", text)
		}
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("no %q in\n%s", w, text)
			}
		}
		for _, w := range not {
			if strings.Contains(text, w) {
				t.Errorf("%q in\n%s", w, text)
			}
		}
	}
	keep := []string{"  web ran  ghcr.io/paper/web@sha256:aa\n", "  backup  /b/projects/paper/backup_1.tar.gz\n"}
	shows(since, append(keep, "nothing was found, compared with", "(2 hours ago)", "That is no proof", openTheApp), []string{"homebutler restore", "Look at this", "Everything since then"})

	s := since
	s.Result = update.Look
	s.Findings = []update.SinceFinding{{Kind: update.SinceReplaced, Look: true, Text: "web has another volume", Next: "Open it"}, {Kind: update.SinceRestart, Text: "once"}}
	s.ArchiveShared, s.ArchiveLacks = true, []string{"/srv/media is not in it: it was excluded"}
	shows(s, append(keep, "⚠️  paper: 1 thing to look at, compared with", "Look at this\n  • web has another volume\n    Next: Open it", "Good to know\n  • once", "holds other apps too", "/srv/media is not in it"), []string{"nothing was found", "No image changed"})
	s.Services = []update.SinceService{{Name: "web", Change: update.KeptImage}}
	shows(s, []string{"No image changed since that backup"}, nil)

	s = since
	s.Result, s.Archive, s.BackupAt, s.Why = update.NoBackup, "", "", "looked in /b"
	s.Services = []update.SinceService{{Name: "web", Image: "x", Change: update.ChangeNotKnown, RunsSince: "2026-12-23T14:00:00Z"}}
	shows(s, []string{"no backup from before was found", "Why: looked in /b.", "run no docker volume prune", "is for the next one", "no health check"}, []string{"Keep these", "nothing was found", "0001"})

	s = since
	s.Result = update.NotReplaced
	shows(s, []string{"nothing was replaced since"}, []string{"Keep these", "nothing was found"})
	s.Result, s.BackupAt = update.TooEarly, "2026-12-20T12:39:00Z"
	shows(s, []string{"too early to tell", "Everything since then counts", "(3 days ago)"}, []string{"nothing was found"})
	s.Installed = true
	shows(s, []string{"homebutler update paper --revert"}, []string{"#go-back"})
}
