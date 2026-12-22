//go:build !windows

package backup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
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
	_, done := realResumer([]string{"busy", filepath.Join(dir, "note-busy")})
	done()
	if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err == nil {
		t.Errorf("called docker %s", calls)
	}
}

// TestMain cannot be killed, so a process of its own is: this one, told by its
// environment to start a resumer and wait.
func TestAKilledBackupIsResumedAtOnce(t *testing.T) {
	if dir := os.Getenv("HOMEBUTLER_TEST_RESUMER"); dir != "" {
		spare, _ := realResumer([]string{"busy", filepath.Join(dir, "note-busy"), "theirs", "", "running", filepath.Join(dir, "note-running"), "un noted", ""})
		spare("theirs")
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
	if strings.Contains(calls(), "unpause theirs") {
		t.Errorf("resumed one that somebody else had paused:\n%s", calls())
	}
	if _, err := os.Stat(filepath.Join(dir, "note-running")); err == nil {
		t.Error("the note about a container that runs again is still there")
	}
}

// A person who sees nothing happen presses Ctrl-C again, or Ctrl-Z.
func TestASecondSignalDoesNotEndABackupThatIsResuming(t *testing.T) {
	if dir := os.Getenv("HOMEBUTLER_TEST_SIGNALS"); dir != "" {
		execDocker = runDocker
		deliberate.Dir = func() (string, error) { return filepath.Join(dir, "notes"), nil }
		_, err := RunContext(context.Background(), dir, Options{})
		writeFile(t, filepath.Join(dir, "said"), fmt.Sprint(err))
		return
	}
	dir := t.TempDir()
	root := oneAppInDocker(t, `touch "$root/resuming"; while [ ! -e "$root/go" ]; do sleep 0.02; done`)
	writeFile(t, filepath.Join(root, "hang"), "")
	cmd := exec.Command(os.Args[0], "-test.run", "^TestASecondSignalDoesNotEndABackupThatIsResuming$")
	cmd.Env = append(os.Environ(), "HOMEBUTLER_TEST_SIGNALS="+dir)
	// Ctrl-Z does nothing to a group whose parents are all in other sessions.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	there := func(name string) func() bool {
		return func() bool { _, err := os.Stat(filepath.Join(root, name)); return err == nil }
	}
	waitFor(t, there("hanging"))
	send := func(signals ...syscall.Signal) {
		for _, s := range signals {
			if err := cmd.Process.Signal(s); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	send(syscall.SIGTSTP, syscall.SIGINT)
	waitFor(t, there("resuming"))
	send(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP)
	writeFile(t, filepath.Join(root, "go"), "")
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatalf("the process ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the process does not end")
	}
	said, _ := os.ReadFile(filepath.Join(dir, "said"))
	pauses, _ := os.ReadFile(filepath.Join(root, "pauses"))
	if !strings.Contains(string(said), "was interrupted") || !strings.Contains(string(pauses), "\nunpause c0 ") {
		t.Errorf("said %q, pauses %q", said, pauses)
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
