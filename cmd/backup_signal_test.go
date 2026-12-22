package cmd

import (
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func sendSelf(t *testing.T, sig os.Signal) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send a signal to a process")
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

// A dropped SSH session killed the backup with its unfinished files, as large
// as the archive, still on the disk.
func TestAClosedTerminalEndsTheBackupAndNotTheProcess(t *testing.T) {
	if signal.Ignored(syscall.SIGHUP) {
		t.Skip("run under nohup")
	}
	ctx, stop := untilInterrupted()
	defer stop()
	sendSelf(t, syscall.SIGHUP)
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("SIGHUP did not end the backup")
	}
	// The shell and the system each send one. By now the context has stopped
	// listening, and this process is only alive if something else does.
	time.Sleep(50 * time.Millisecond)
	sendSelf(t, syscall.SIGHUP)
	time.Sleep(50 * time.Millisecond)
}

func TestABackupUnderNohupOutlivesTheTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no nohup")
	}
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Ignore(syscall.SIGHUP)
		defer signal.Reset(syscall.SIGHUP)
	}
	ctx, stop := untilInterrupted()
	defer stop()
	sendSelf(t, syscall.SIGHUP)
	select {
	case <-ctx.Done():
		t.Fatal("SIGHUP ended a backup that was told to ignore it")
	case <-time.After(200 * time.Millisecond):
	}
}
