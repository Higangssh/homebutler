//go:build !windows

package backup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Taken before init replaces it: no other test may start one.
var realResumer = startResumer

// resumerDocker is a docker that fails the first unpause and writes down each.
func resumerDocker(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	writeFile(t, filepath.Join(dir, "docker"), `#!/bin/sh
echo "$*" >>"`+dir+`/calls"
case $1 in
unpause) [ "$2" = busy ] && [ ! -e "`+dir+`/tried" ] && touch "`+dir+`/tried" && exit 1; [ "$2" != running ] ;;
inspect) [ "$4" = running ] && echo false || echo true ;;
esac
`)
	if err := os.Chmod(filepath.Join(dir, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, note := range []string{"note-busy", "note-running"} {
		writeFile(t, filepath.Join(dir, note), "{}")
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_HOST", "unix:///nowhere")
	return dir
}

func TestTheResumerDoesNothingWhenTheBackupEndedItself(t *testing.T) {
	dir := resumerDocker(t)
	realResumer([]string{"busy", filepath.Join(dir, "note-busy")})()
	if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err == nil {
		t.Errorf("called docker %s", calls)
	}
}

// TestMain cannot be killed, so a process of its own is: this one, told by its
// environment to start a resumer and wait.
func TestAKilledBackupIsResumedAtOnce(t *testing.T) {
	if dir := os.Getenv("HOMEBUTLER_TEST_RESUMER"); dir != "" {
		realResumer([]string{"busy", filepath.Join(dir, "note-busy"), "running", filepath.Join(dir, "note-running"), "un noted", ""})
		_ = os.WriteFile(filepath.Join(dir, "ready"), nil, 0o644)
		time.Sleep(time.Minute)
		return
	}
	dir := resumerDocker(t)
	cmd := exec.Command(os.Args[0], "-test.run", "^TestAKilledBackupIsResumedAtOnce$")
	cmd.Env = append(os.Environ(), "HOMEBUTLER_TEST_RESUMER="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(dir, "ready")); return err == nil })
	// The whole group, as a closing terminal or an impatient person does.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	calls := func() string {
		data, _ := os.ReadFile(filepath.Join(dir, "calls"))
		return string(data)
	}
	waitFor(t, func() bool { return strings.Count(calls(), "unpause busy") == 2 })
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(dir, "note-busy")); return err != nil })
	for _, want := range []string{"unpause running", "unpause un noted"} {
		if !strings.Contains(calls(), want) {
			t.Errorf("never asked for %q:\n%s", want, calls())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "note-running")); err == nil {
		t.Error("the note about a container that runs again is still there")
	}
}

func waitFor(t *testing.T, is func() bool) {
	t.Helper()
	for range 1000 {
		if is() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("waited 20 seconds for nothing")
}
