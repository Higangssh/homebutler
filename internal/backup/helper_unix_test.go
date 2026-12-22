//go:build !windows

package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// interruptSelf sends this process the signal a user would, and waits until
// the job has taken it.
func interruptSelf(t *testing.T) {
	t.Helper()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if StopRequested() {
			time.Sleep(10 * time.Millisecond) // the context ends just after
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the signal was not taken")
}

func TestASignalDuringARestorePutsEverythingBack(t *testing.T) {
	t.Cleanup(func() { stopRequested.Store(false) })
	s := twoSites(t)
	d := useDocker(t, &fakeContainer{id: "c1", name: "app", status: "running", mounts: []map[string]any{bindOf(s.dir, true)}})
	d.on["stop"] = func([]string) error { interruptSelf(t); return nil }

	_, err := s.restore()
	if !errors.Is(err, ErrInterrupted) || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v, want ErrInterrupted saying nothing was changed", err)
	}
	wantContents(t, s.path("a"), "f=a2 n=a2")
	wantContents(t, s.path("b"), "f=b2 n=b2")
	wantNothingLeft(t, filepath.Dir(s.dir))
	if d.find("c1").status != "running" {
		t.Error("the container was not started again")
	}
	WaitIdle() // the job is over; this must not hang
}

func TestASignalAfterTheSwapDoesNotClaimNothingHappened(t *testing.T) {
	t.Cleanup(func() { stopRequested.Store(false) })
	s := oneSite(t)
	d := useDocker(t, &fakeContainer{id: "c1", name: "app", status: "running", mounts: []map[string]any{bindOf(s.dir, true)}})
	d.on["start"] = func([]string) error { interruptSelf(t); return nil }
	result, err := s.restore()
	if !errors.Is(err, ErrInterrupted) || !strings.Contains(err.Error(), "the data was restored") || result == nil {
		t.Fatalf("result = %v, err = %v", result, err)
	}
	wantContents(t, s.path("data"), oneOld)
	if d.find("c1").status != "running" {
		t.Error("the container was not started")
	}
}

// A helper that is still running when the job is interrupted is removed before
// helper returns: nothing may write once the lock is free.
func TestAnInterruptedHelperIsRemoved(t *testing.T) {
	t.Cleanup(func() { stopRequested.Store(false) })
	saved := execDocker
	t.Cleanup(func() { execDocker = saved })

	var name, removed string
	execDocker = func(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
		switch args[0] {
		case "run":
			line := strings.Join(args, " ")
			for _, want := range []string{"--label " + helperLabel + "=restore", helperFolderLabel + "=", helperPidLabel + "=" + strconv.Itoa(os.Getpid())} {
				if !strings.Contains(line, want) {
					t.Errorf("helper started without %s: %s", want, line)
				}
			}
			name = args[4]
			if stdin == nil {
				t.Error("no stdin: the watchdog would stop the script at once")
			}
			interruptSelf(t)
			<-ctx.Done()
			return "", ctx.Err()
		case "rm":
			removed = args[2]
		}
		return "", nil
	}
	j := startJob("restore", t.TempDir())
	defer j.end()
	if _, err := j.helper(helperRun{script: "sleep 100"}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if name == "" || removed != name {
		t.Errorf("started %q, removed %q", name, removed)
	}
}

func TestLeftoverHelpersOfThisFolderAreRemoved(t *testing.T) {
	d := useDocker(t)
	j := startJob("restore", "/bk")
	defer j.end()
	live := strconv.Itoa(os.Getppid())
	d.leftovers = strings.Join([]string{
		"dead|0|/bk", "alive|" + live + "|/bk", "elsewhere|0|/other", "same-pid|" + strconv.Itoa(os.Getpid()) + "|/bk",
	}, "\n")
	if err := j.removeLeftoverHelpers(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.called("rm"), ","); got != "rm -f dead,rm -f same-pid" {
		t.Errorf("removed %q", got)
	}
	if ps := d.called("ps"); len(ps) != 1 || !strings.Contains(ps[0], "label="+helperLabel) {
		t.Errorf("listed with %q: only labelled containers may be looked at", ps)
	}
}

func TestDockerErrorsCarryTheReason(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'pulling' >&2\necho 'docker: no space left on device' >&2\necho >&2\necho \"Run 'docker run --help' for more information\" >&2\n{ ps -o pgid= -p $$ || cut -d' ' -f5 /proc/$$/stat; } >" + bin + "/pgid 2>/dev/null\nexit 125\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := runDocker(context.Background(), nil, "run")
	if err == nil || err.Error() != "docker: no space left on device (exit status 125)" {
		t.Errorf("err = %v", err)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Error("the exit status is lost")
	}
	// Ctrl-C reaches the terminal's whole foreground group.
	pgid, _ := os.ReadFile(filepath.Join(bin, "pgid"))
	if got := strings.TrimSpace(string(pgid)); got == "" || got == strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("docker ran in this process's group (%q)", got)
	}
}

// The scripts that swap a volume's contents, run on a folder. They need the
// stat and find of Linux, so a Mac skips this.
func TestVolumeSwapScripts(t *testing.T) {
	if out, err := exec.Command("stat", "-c", "%a", "/").CombinedOutput(); err != nil {
		t.Skipf("no GNU or busybox stat here: %s", out)
	}
	setup := func(t *testing.T) (target string, run func(script string) error) {
		target = tree(t, filepath.Join(t.TempDir(), "target"), map[string]string{
			"db": "new", "db-wal": "new", ".hidden": "new", "dir/f": "new", "-dash": "new",
			".homebutler-restore-1/new/db": "old", ".homebutler-restore-1/new/.conf": "old", ".homebutler-restore-1/new/sub/x": "old",
		})
		if err := os.Chmod(filepath.Join(target, ".homebutler-restore-1", "new"), 0o711); err != nil {
			t.Fatal(err)
		}
		return target, func(script string) error {
			cmd := exec.Command("sh", "-c", strings.ReplaceAll(script, "/target", target), "sh", ".homebutler-restore-1", "root")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Logf("%s", out)
			}
			return err
		}
	}
	const before = "-dash=new .hidden=new db=new db-wal=new dir/f=new"
	visible := func(t *testing.T, target string) string {
		var out []string
		entries, err := os.ReadDir(target)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			path := filepath.Join(target, e.Name())
			switch {
			case e.Name() == ".homebutler-restore-1":
			case e.IsDir():
				out = append(out, e.Name()+"/"+contents(t, path))
			default:
				data, _ := os.ReadFile(path)
				out = append(out, e.Name()+"="+string(data))
			}
		}
		return strings.Join(out, " ")
	}
	mode := func(target string) os.FileMode {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}

	t.Run("swap and undo", func(t *testing.T) {
		target, run := setup(t)
		if err := run(swapScript); err != nil {
			t.Fatal(err)
		}
		if got := visible(t, target); got != ".conf=old db=old sub/x=old" || mode(target) != 0o711 {
			t.Errorf("after the swap: %s, mode %o", got, mode(target))
		}
		if err := run(undoScript); err != nil {
			t.Fatal(err)
		}
		if got := visible(t, target); got != before || mode(target) != 0o755 {
			t.Errorf("after undoing it: %s, mode %o", got, mode(target))
		}
	})
	t.Run("undo of half a swap", func(t *testing.T) {
		target, run := setup(t)
		w := filepath.Join(target, ".homebutler-restore-1")
		tree(t, filepath.Join(w, "old"), nil)
		if err := os.WriteFile(filepath.Join(w, "was"), []byte(strconv.Itoa(os.Getuid())+":"+strconv.Itoa(os.Getgid())+" 755\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(target, "db"), filepath.Join(w, "old", "db")); err != nil {
			t.Fatal(err)
		}
		if err := run(undoScript); err != nil {
			t.Fatal(err)
		}
		if got := visible(t, target); got != before {
			t.Errorf("after undoing it: %s", got)
		}
	})
	t.Run("undo of nothing", func(t *testing.T) {
		target, run := setup(t)
		if err := run(undoScript); err != nil {
			t.Fatal(err)
		}
		if got := visible(t, target); got != before {
			t.Errorf("changed to %s", got)
		}
	})
}
