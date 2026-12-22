//go:build !windows

package deliberate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// tellingDocker is a docker whose run does what start says, writes down what it
// was asked and by whom, and says so when it has ended.
func tellingDocker(t *testing.T, start string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	script := `#!/bin/sh
echo "$*" >>"` + dir + `/calls"
[ "$1" = run ] || exit 0
echo $$ >"` + dir + `/pid"
` + start + `
touch "` + dir + `/ended"
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_HOST", "unix:///nowhere")
	return dir
}

func said(dir, file string) string {
	data, _ := os.ReadFile(filepath.Join(dir, file))
	return strings.TrimSpace(string(data))
}

func hasEnded(dir string) bool { _, err := os.Stat(filepath.Join(dir, "ended")); return err == nil }

func TestTellLastsAsLongAsTheJob(t *testing.T) {
	dir := tellingDocker(t, "cat")
	over, err := Tell(context.Background(), "backup", []string{"web", "db"})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Fields(said(dir, "calls"))
	for _, want := range []string{"--rm", "-i", "homebutler.holds=backup", "homebutler.containers=web,db"} {
		if !strings.Contains(" "+strings.Join(args, " ")+" ", " "+want+" ") {
			t.Errorf("docker %v is without %s", args, want)
		}
	}
	if name := args[4]; !sharedName.MatchString(name) || !OwnContainer(name) {
		t.Errorf("it is called %q", name)
	}
	// A Ctrl-C in the terminal goes to this process's group.
	pid, _ := strconv.Atoi(said(dir, "pid"))
	if group, err := syscall.Getpgid(pid); pid == 0 || err != nil || group == syscall.Getpgrp() {
		t.Errorf("docker (pid %d) is in group %d, that of this process, or not there: %v", pid, group, err)
	}
	if hasEnded(dir) {
		t.Fatal("it ended before the job did")
	}
	over()
	if !hasEnded(dir) {
		t.Error("it goes on after the job")
	}
	over()
}

func TestTellEndsWhenTheJobIsKilled(t *testing.T) {
	if dir := os.Getenv("HOMEBUTLER_TEST_TELL"); dir != "" {
		if _, err := Tell(context.Background(), "backup", []string{"web"}); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "ready"), nil, 0o644)
		time.Sleep(time.Minute)
		return
	}
	dir := tellingDocker(t, "cat")
	cmd := exec.Command(os.Args[0], "-test.run", "^TestTellEndsWhenTheJobIsKilled$")
	cmd.Env = append(os.Environ(), "HOMEBUTLER_TEST_TELL="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	wait := func(is func() bool) bool {
		for range 500 {
			if is() {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}
	ready := wait(func() bool { _, err := os.Stat(filepath.Join(dir, "ready")); return err == nil })
	early := hasEnded(dir)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if !ready || early {
		t.Fatalf("ready %v, ended before the kill %v", ready, early)
	}
	if !wait(func() bool { return hasEnded(dir) }) {
		t.Error("a killed backup goes on saying that it has the container")
	}
}

func TestTellGivesUp(t *testing.T) {
	saved := tellTimeout
	t.Cleanup(func() { tellTimeout = saved })

	tellingDocker(t, "echo no such image >&2; exit 125")
	if _, err := Tell(context.Background(), "backup", []string{"web"}); err == nil || !strings.Contains(err.Error(), "no such image") {
		t.Errorf("err = %v", err)
	}

	// A registry that does not answer.
	tellTimeout = 300 * time.Millisecond
	dir := tellingDocker(t, "exec sleep 30")
	began := time.Now()
	if _, err := Tell(context.Background(), "backup", []string{"web"}); err == nil || time.Since(began) > 10*time.Second {
		t.Errorf("err = %v after %s", err, time.Since(began))
	}
	if calls := said(dir, "calls"); !strings.Contains(calls, "rm -f homebutler-hold-") {
		t.Errorf("what docker may have made is still there:\n%s", calls)
	}

	tellTimeout = time.Minute
	tellingDocker(t, "exec sleep 30")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	began = time.Now()
	if _, err := Tell(ctx, "backup", []string{"web"}); err == nil || time.Since(began) > 10*time.Second {
		t.Errorf("interrupted: err = %v after %s", err, time.Since(began))
	}
}
