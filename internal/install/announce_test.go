package install

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
)

// What ends an app's containers is announced to the watcher, one container at
// a time and only for one that was running, so a removal is not recorded as a
// crash. One that failed excuses nothing.
func TestEndingAnAppIsNotACrash(t *testing.T) {
	run := time.Date(2026, 12, 22, 4, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		action, command string
		do              func() error
	}{
		{"uninstall", "down", func() error { _, err := Uninstall("uptime-kuma"); return err }},
		{"purge", "down -v", func() error { _, err := Purge("uptime-kuma"); return err }},
		{"install", "up -d", func() error { _, err := Install(Registry["uptime-kuma"], InstallOptions{}); return err }},
	} {
		for _, fails := range []bool{false, true} {
			withInstalledCompose(t, "uptime-kuma", fakeCompose{})
			dir := t.TempDir()
			savedDir, savedWait := deliberate.Dir, waitUp
			deliberate.Dir = func() (string, error) { return dir, nil }
			waitUp = func(App) error { return nil }
			t.Cleanup(func() { deliberate.Dir, waitUp = savedDir, savedWait })

			dockerStdout = func(args ...string) (string, error) {
				switch {
				case slices.Contains(args, "ps"):
					return strings.Repeat("a", 64) + "\n" + strings.Repeat("b", 64) + "\n" + strings.Repeat("c", 64), nil
				case args[0] == "inspect":
					started := run.Format(time.RFC3339Nano)
					return strings.Repeat("a", 64) + "|/web|running|0|" + started + "|0\n" +
						strings.Repeat("b", 64) + "|/db|running|0|" + started + "|0\n" +
						strings.Repeat("c", 64) + "|/looping|restarting|4|" + started + "|1", nil
				}
				return "", nil
			}
			var ended time.Time
			dockerCmd = func(args ...string) (string, error) {
				if strings.HasSuffix(strings.Join(args, " "), " "+tt.command) {
					ended = time.Now()
					if fails {
						return "", errors.New("exit status 1")
					}
				}
				return "", nil
			}
			if err := tt.do(); (err != nil) != fails {
				t.Fatalf("%s: %v", tt.action, err)
			}
			if ended.IsZero() {
				t.Fatalf("%s never ran compose %s", tt.action, tt.command)
			}
			for _, name := range []string{"web", "db"} {
				// The container is gone, so when its run started is not known.
				action, excused := deliberate.ClaimDeath(name, ended, time.Time{}, ended)
				if excused == fails || excused && action != tt.action {
					t.Errorf("%s, failed=%v: death of %s excused=%v as %q", tt.action, fails, name, excused, action)
				}
				if _, again := deliberate.ClaimDeath(name, time.Now(), time.Time{}, time.Now()); again {
					t.Errorf("%s, failed=%v: a second death of %s was excused too", tt.action, fails, name)
				}
			}
			if _, excused := deliberate.ClaimDeath("looping", ended, time.Time{}, ended); excused {
				t.Errorf("%s: a container between two crashes had no run to end", tt.action)
			}
		}
	}
}

// A new container is there for a moment before it starts, and one homebutler has
// just made is not down.
func TestAFirstInstallIsAnnounced(t *testing.T) {
	withInstalledCompose(t, "uptime-kuma", fakeCompose{})
	dir := t.TempDir()
	savedDir, savedWait := deliberate.Dir, waitUp
	deliberate.Dir = func() (string, error) { return dir, nil }
	waitUp = func(App) error { return nil }
	t.Cleanup(func() { deliberate.Dir, waitUp = savedDir, savedWait })
	began := time.Now()
	var pulled []string
	var during map[string]bool
	dockerStdout = func(args ...string) (string, error) {
		switch {
		case slices.Contains(args, "--images"):
			return "here:latest\nmissing:1", nil
		case args[0] == "image" && args[len(args)-1] == "missing:1":
			return "", errors.New("No such image: missing:1")
		}
		return "", nil
	}
	dockerCmd = func(args ...string) (string, error) {
		if args[0] == "pull" {
			// It can take longer than an action is believed to go on.
			pulled = append(pulled, args[len(args)-1])
			if during != nil || len(deliberate.Acting(began)) != 0 {
				t.Error("announced before the image was there")
			}
			return "", errors.New("no route to host")
		}
		if slices.Contains(args, "up") {
			during = deliberate.Acting(began)
		}
		return "", nil
	}
	if _, err := Install(Registry["uptime-kuma"], InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := during["uptime-kuma"]; !ok {
		t.Errorf("announced %v", during)
	}
	// One that is here stays as it is: an install is not an update.
	if !slices.Equal(pulled, []string{"missing:1"}) {
		t.Errorf("pulled %v first", pulled)
	}
	if _, excused := deliberate.ClaimDeath("uptime-kuma", time.Now(), time.Time{}, time.Now()); excused {
		t.Error("a crash right after a first install was excused")
	}
}

// The stop before an earlier install's state is copied out is announced too.
// The down after it finds the container stopped, so nothing else would be.
func TestStoppingAnAppToCopyItsStateIsNotACrash(t *testing.T) {
	f := &fakeDocker{ids: "abc123\n", mounts: legacyMounts}
	appDir, compose := withScriptedDocker(t, f)
	writeLegacyInstall(t, appDir)
	dir := t.TempDir()
	savedDir := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = savedDir })

	id := strings.Repeat("a", 64)
	state := "running"
	var stopped time.Time
	dockerCmd = func(args ...string) (string, error) {
		if strings.Join(args, " ") == compose+" stop" {
			state, stopped = "exited", time.Now()
		}
		return f.run(args...)
	}
	dockerStdout = func(args ...string) (string, error) {
		switch {
		case slices.Contains(args, "ps"):
			return id, nil
		case args[0] == "inspect":
			return id + "|/filebrowser|" + state + "|0|2026-12-22T04:00:00Z|0", nil
		}
		return "", nil
	}
	if _, err := Uninstall("filebrowser"); err != nil {
		t.Fatal(err)
	}
	if stopped.IsZero() {
		t.Fatal("the container was not stopped")
	}
	if action, ok := deliberate.ClaimDeath("filebrowser", stopped, time.Time{}, stopped); !ok || action != "stop" {
		t.Errorf("the stop's death excused=%v as %q", ok, action)
	}
}
