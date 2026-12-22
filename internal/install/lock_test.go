package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func appFolder(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(BaseDir(), name)
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveInstalled(installedApp{Name: name, Path: dir, Port: "8080"}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOneJobHasAnApp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "") // no docker: what gets past the lock fails, and changes nothing
	dir := appFolder(t, "gitea")

	lock, err := LockApp("gitea", "an update")
	if err != nil {
		t.Fatal(err)
	}
	_, installErr := Install(Registry["gitea"], InstallOptions{})
	_, uninstallErr := Uninstall("gitea")
	_, purgeErr := Purge("gitea")
	_, dataErr := LockData([]string{filepath.Join(dir, "data")}, "a backup")
	for what, err := range map[string]error{"install": installErr, "uninstall": uninstallErr, "purge": purgeErr, "backup": dataErr} {
		if !errors.Is(err, ErrAppBusy) || !strings.Contains(err.Error(), "an update (pid ") {
			t.Errorf("%s during an update: %v", what, err)
		}
	}
	if release, err := LockData([]string{BaseDir() + "/gitea-other", t.TempDir()}, "a backup"); err != nil {
		t.Errorf("a backup of something else: %v", err)
	} else {
		release()
	}

	lock.Release()
	release, err := LockData([]string{filepath.Join(dir, "data")}, "a backup")
	if err != nil {
		t.Fatalf("after the update: %v", err)
	}
	if _, err := LockApp("gitea", "an update"); !errors.Is(err, ErrAppBusy) || !strings.Contains(err.Error(), "a backup (pid ") {
		t.Errorf("an update during a backup: %v", err)
	}
	release()
}

func TestAnUpdateThatWasCutOffKeepsOtherJobsAway(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := appFolder(t, "gitea")
	if err := os.Mkdir(UpdateDir("gitea"), 0o700); err != nil {
		t.Fatal(err)
	}
	for note, cut := range map[string]bool{
		`{"state":"switching","finished":false}`: true,
		`{"state":"upda`:                         true,
		`{"state":"updated","finished":true}`:    false,
	} {
		if err := os.WriteFile(filepath.Join(UpdateDir("gitea"), UpdateNoteName), []byte(note), 0o600); err != nil {
			t.Fatal(err)
		}
		l, err := lockSettled("gitea", "an install")
		says := "Run homebutler update gitea first"
		if note == `{"state":"upda` { // which that command refuses
			says = "then move that file away"
		}
		if (err != nil) != cut || cut && !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", note, err)
		}
		if err == nil {
			l.Release()
		}
		release, err := LockData([]string{filepath.Join(dir, "data")}, "a restore")
		if (err != nil) != cut {
			t.Errorf("%s: a restore: %v", note, err)
		}
		if err == nil {
			release()
		}
	}
}

// Made by a run with sudo, the lock file keeps what that wrote in it.
func TestAJobThatIsGoneIsNotNamedAsTheHolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	appFolder(t, "gitea")
	file := filepath.Join(BaseDir(), ".gitea.lock")
	if err := os.WriteFile(file, []byte("an update (pid 2147483646, since 2026-01-01T00:00:00Z)"), 0o444); err != nil {
		t.Fatal(err)
	}
	l, err := LockApp("gitea", "a backup")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	_, err = LockApp("gitea", "a purge")
	if !errors.Is(err, ErrAppBusy) || strings.Contains(err.Error(), "an update") {
		t.Errorf("err = %v", err)
	}
}
