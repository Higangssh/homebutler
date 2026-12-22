//go:build !windows

package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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
	if err := j.removeLeftoverHelpers(""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.called("rm"), ","); got != "rm -f dead,rm -f same-pid" {
		t.Errorf("removed %q", got)
	}
	// A backup clears away its own only: one of a restore may be in the middle
	// of a swap, which it finishes by itself.
	if err := j.removeLeftoverHelpers("backup"); err != nil {
		t.Fatal(err)
	}
	ps := d.called("ps")
	if len(ps) != 2 || !strings.Contains(ps[0], "label="+helperLabel+" ") || !strings.Contains(ps[1], "label="+helperLabel+"=backup ") {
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
	if err == nil || err.Error() != "exit status 125: docker: no space left on device" {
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
			insidePrefix + "plan/todo":              "new", // the app's, for all its name
			insidePrefix + "20250101-000000":        "new", // and so is a file
			".homebutler-restore-1-0000000a/new/db": "old", ".homebutler-restore-1-0000000a/new/.conf": "old", ".homebutler-restore-1-0000000a/new/sub/x": "old",
		})
		if err := os.Chmod(filepath.Join(target, ".homebutler-restore-1-0000000a", "new"), 0o711); err != nil {
			t.Fatal(err)
		}
		return target, func(script string) error {
			cmd := exec.Command("sh", "-c", strings.ReplaceAll(script, "/target", target), "sh", ".homebutler-restore-1-0000000a", "root")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Logf("%s", out)
			}
			return err
		}
	}
	const before = "-dash=new .hidden=new " + insidePrefix + "20250101-000000=new " + insidePrefix + "plan/todo=new db=new db-wal=new dir/f=new"
	visible := func(t *testing.T, target string) string {
		var out []string
		entries, err := os.ReadDir(target)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			path := filepath.Join(target, e.Name())
			switch {
			case e.Name() == ".homebutler-restore-1-0000000a":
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
		w := filepath.Join(target, ".homebutler-restore-1-0000000a")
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
	t.Run("undo after an app started in the middle", func(t *testing.T) {
		target, run := setup(t)
		w := filepath.Join(target, ".homebutler-restore-1-0000000a")
		tree(t, filepath.Join(w, "old"), nil)
		if err := os.WriteFile(filepath.Join(w, "was"), []byte(strconv.Itoa(os.Getuid())+":"+strconv.Itoa(os.Getgid())+" 755\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(target, "dir"), filepath.Join(w, "old", "dir")); err != nil {
			t.Fatal(err)
		}
		tree(t, target, map[string]string{"dir/empty-start": "anew"})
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

// The scripts that fill a volume's staging and copy its old data, run on
// folders.
func TestVolumeStageAndKeepScripts(t *testing.T) {
	// They ask for pipefail, which the sh of the helper image has and the one
	// of Debian and Ubuntu may not.
	shell := "sh"
	if bash, err := exec.LookPath("bash"); err == nil {
		shell = bash
	}
	const own = stagePrefix + "1-0000000a"
	run := func(t *testing.T, script, dir string, stdin io.Reader, args ...string) (string, error) {
		t.Helper()
		// The watchdog kills process 1, which here is not the container's.
		script = strings.TrimPrefix(script, helperWatchdog)
		script = strings.NewReplacer("/target", dir+"/target", "/kept", dir+"/kept").Replace(script)
		cmd := exec.Command(shell, append([]string{"-c", script, "sh"}, args...)...)
		cmd.Stdin = stdin
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	t.Run("stage", func(t *testing.T) {
		const notes = stagePrefix + "notes/readme" // the app's, for all its name
		dir := t.TempDir()
		deeper := "sub/" + insidePrefix + "20260101-000000" // not one of homebutler's: those are at the top
		if runtime.GOOS == "darwin" {
			deeper = "sub/x" // bsdtar takes the pattern to match at any depth
		}
		archived := tree(t, filepath.Join(dir, "archived"), map[string]string{
			"db": "old", ".conf": "old", deeper: "the app's", notes: "old",
			insidePrefix + "20260101-000000/db": "older", stagePrefix + "9-0000000a/new/db": "staging",
		})
		payload := filepath.Join(dir, "p.tar.gz")
		if out, err := exec.Command("tar", "czf", payload, "-C", archived, ".").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		target := tree(t, filepath.Join(dir, "target"), map[string]string{
			"db": "new", notes: "live", stagePrefix + "7-0000000a/new/db": "unused", stagePrefix + "8-0000000a/old/db": "moved aside",
		})
		f, err := os.Open(payload)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		// It only says what it found until it is told that those are dead.
		foreign := []string{stagePrefix + "7-0000000a", stagePrefix + "8-0000000a"}
		if out, err := run(t, stageScript, dir, f, own, "--"); err != nil || !slices.Equal(ourNames(out), foreign) {
			t.Fatalf("%v: %q, want the other restores' folders", err, out)
		}
		wantContents(t, target, stagePrefix+"7-0000000a/new/db=unused "+stagePrefix+"8-0000000a/old/db=moved aside "+notes+"=live db=new")
		stageArgs := append(append([]string{own}, foreign...), "--", insidePrefix+"20260101-000000", stagePrefix+"9-0000000a")
		if out, err := run(t, stageScript, dir, f, stageArgs...); err != nil || out != "" {
			t.Fatalf("%v: %s", err, out)
		}
		wantContents(t, filepath.Join(target, own, "new"), ".conf=old "+notes+"=old db=old "+deeper+"=the app's")
		wantContents(t, filepath.Join(target, filepath.Dir(notes)), "readme=live")
		if _, err := os.Stat(filepath.Join(target, stagePrefix+"7-0000000a")); !os.IsNotExist(err) {
			t.Error("staging that was never used is still there")
		}
		wantContents(t, filepath.Join(target, stagePrefix+"8-0000000a"), "old/db=moved aside")

		// Cut short, it must not pass for a whole one.
		if out, err := run(t, stageScript, dir, strings.NewReader("\x1f\x8b"), stagePrefix+"2-0000000a", stagePrefix+"8-0000000a", own, "--"); err == nil {
			t.Errorf("a payload cut short was staged: %s", out)
		}
	})

	keepSite := func(t *testing.T, files map[string]string) (dir string) {
		dir = t.TempDir()
		tree(t, filepath.Join(dir, "target"), files)
		tree(t, filepath.Join(dir, "kept"), nil)
		return dir
	}
	t.Run("keep", func(t *testing.T) {
		dir := keepSite(t, map[string]string{
			"db": "new", ".hidden": "new", own + "/new/db": "old",
			stagePrefix + "notes/readme": "new", insidePrefix + "plan/todo": "new", insidePrefix + "20260101-000000/db": "older",
			// A swap that was cut off in its first half, and one after it.
			stagePrefix + "7-0000000a/old/dir/f": "new", stagePrefix + "7-0000000a/old/db": "a copy the app has made anew",
			stagePrefix + "8-0000000a/old/db": "kept elsewhere", stagePrefix + "8-0000000a/swapping": "",
			// The app's: a file and a link of such names.
			insidePrefix + "20250101-000000": "new", "elsewhere/f": "new",
		})
		link := stagePrefix + "9-0000000a"
		if err := os.Symlink("elsewhere", filepath.Join(dir, "target", link)); err != nil {
			t.Fatal(err)
		}
		if out, err := run(t, keepScript, dir, nil, own, keptUnfinished); err != nil || out != "" {
			t.Fatalf("%v: %s", err, out)
		}
		for _, at := range []string{"kept", "target"} {
			at = filepath.Join(dir, at, link)
			if to, err := os.Readlink(at); err != nil || to != "elsewhere" {
				t.Errorf("the app's link is now %q, %v", to, err)
			}
			_ = os.Remove(at)
		}
		const file, mine, rest = insidePrefix + "20250101-000000=new ", insidePrefix + "plan/todo=new ", stagePrefix + "notes/readme=new db=new dir/f=new elsewhere/f=new"
		wantContents(t, filepath.Join(dir, "kept"), ".hidden=new "+file+mine+rest)
		wantContents(t, filepath.Join(dir, "target"), ".hidden=new "+file+insidePrefix+"20260101-000000/db=older "+mine+own+"/new/db=old "+rest)
	})
	t.Run("keep of an empty volume", func(t *testing.T) {
		dir := keepSite(t, map[string]string{own + "/new/db": "old"})
		if out, err := run(t, keepScript, dir, nil, own, keptUnfinished); err != nil || out != "empty" {
			t.Errorf("%v: %q, want empty", err, out)
		}
	})
	t.Run("keep of a volume with one oddly named folder", func(t *testing.T) {
		dir := keepSite(t, map[string]string{insidePrefix + "plan/todo": "new", own + "/new/db": "old"})
		if out, err := run(t, keepScript, dir, nil, own, keptUnfinished); err != nil || out != "" {
			t.Fatalf("%v: %q", err, out)
		}
		wantContents(t, filepath.Join(dir, "kept"), insidePrefix+"plan/todo=new")
	})
	t.Run("without keeping", func(t *testing.T) {
		dir := keepSite(t, map[string]string{"db": "new", own + "/new/db": "old", stagePrefix + "7-0000000a/old/dir/f": "new"})
		if out, err := run(t, keepScript, dir, nil, own, ""); err != nil || out != "" {
			t.Fatalf("%v: %s", err, out)
		}
		wantContents(t, filepath.Join(dir, "kept"), "")
		wantContents(t, filepath.Join(dir, "target"), own+"/new/db=old db=new dir/f=new")
	})
	t.Run("a copy that fails", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("needs a user that permissions apply to")
		}
		dir := keepSite(t, map[string]string{"db": "new", "sub/f": "new"})
		if err := os.Chmod(filepath.Join(dir, "target", "sub", "f"), 0); err != nil {
			t.Fatal(err)
		}
		if out, err := run(t, keepScript, dir, nil, own, keptUnfinished); err == nil {
			t.Errorf("half a copy passed for a whole one: %s", out)
		}
		if _, err := os.Stat(filepath.Join(dir, "kept", keptUnfinished)); err != nil {
			t.Error("half a copy is not marked as one")
		}
	})
}

func TestAnInterruptedDrillRemovesWhatItStarted(t *testing.T) {
	t.Cleanup(func() { stopRequested.Store(false) })
	calls := drillDocker(t, `"inspect --format") echo true ;;`)
	archive := createDrillArchive(t, []ServiceInfo{{Name: "gitea", Image: "g"}})
	dir := t.TempDir()
	began := time.Now()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for range 1000 {
			if strings.Contains(calls(), "inspect --format") {
				_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	_, err := RunDrill("gitea", DrillOptions{Archive: archive, BackupDir: dir})
	<-sent
	if !errors.Is(err, ErrInterrupted) || time.Since(began) > 15*time.Second {
		t.Errorf("err = %v after %s", err, time.Since(began))
	}
	if said := calls(); !strings.Contains(said, "rm -f -v drill-gitea-") || !strings.Contains(said, "network rm drill-net-") {
		t.Errorf("left what it started:\n%s", said)
	}
	if records, _ := ListDrillRecords(dir); len(records) != 0 {
		t.Errorf("recorded %+v, although nothing was found out", records)
	}
}
