package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/util"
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

// Root writes nothing into another user's lock file, so what is in there while
// root has it is from before.
func TestTheHolderIsNotNamedByWhatIsLeftInTheFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	appFolder(t, "gitea")
	file := filepath.Join(BaseDir(), ".gitea.lock")
	busy := func() string {
		t.Helper()
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := filelock.Try(f); err != nil {
			t.Fatal(err)
		}
		_, err = LockApp("gitea", "a purge")
		if !errors.Is(err, ErrAppBusy) {
			t.Fatalf("err = %v", err)
		}
		return err.Error()
	}

	// A dashboard that did an update still runs when root's backup begins.
	l, err := LockApp("gitea", "an update")
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
	if said := busy(); !strings.HasPrefix(said, "another homebutler job is") {
		t.Errorf("after an update by a process that still runs: %s", said)
	}

	// One that was killed, and its number is another process's by now.
	self := func(since time.Time) string {
		return fmt.Sprintf("an install (pid %d, since %s)", os.Getpid(), since.Format(time.RFC3339))
	}
	for says, named := range map[string]bool{
		self(time.Now()):                 true,
		self(time.Now().Add(-time.Hour)): false,
	} {
		if err := os.WriteFile(file, []byte(says), 0o600); err != nil {
			t.Fatal(err)
		}
		if util.ProcessStart(os.Getpid()).IsZero() {
			continue // not known on this system
		}
		if said := busy(); strings.HasPrefix(said, says) != named {
			t.Errorf("%s: %s", says, said)
		}
	}
}

func TestOwnContainer(t *testing.T) {
	for name, own := range map[string]bool{
		UpdateHelper("gitea"): true, UpdateHelper("uptime-kuma") + "-measure-612": true, "homebutler-hold-12-0a1b2c3d": true,
		"homebutler-update-checker": false, "gitea": false, "homebutler": false, UpdateHelper("gitea") + "-measure-x": false,
	} {
		if OwnContainer(name) != own {
			t.Errorf("%s: %v", name, !own)
		}
	}
}
