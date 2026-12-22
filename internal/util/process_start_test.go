package util

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestProcessStart(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("not known here")
	}
	// A name that could be taken for the fields after it.
	odd := t.TempDir() + "/a) S 1 2"
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sleep, odd); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // so that this process is older
	before := time.Now()
	cmd := &exec.Cmd{Path: odd, Args: []string{"sleep", "60"}}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	// Linux counts in hundredths of a second, and rounds down.
	if got := ProcessStart(cmd.Process.Pid); got.Before(before.Add(-50*time.Millisecond)) || got.After(time.Now()) {
		t.Errorf("a process that was started at %v started at %v", before, got)
	}
	if got := ProcessStart(os.Getpid()); got.IsZero() || got.After(before) || before.Sub(got) > time.Hour {
		t.Errorf("this process started at %v", got)
	}
	if !ProcessStart(-1).IsZero() {
		t.Error("no process has pid -1")
	}
}
