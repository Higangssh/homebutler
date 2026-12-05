//go:build !windows

package chat

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A device opens for writing without complaint and swallows every entry, so
// the open succeeding is not enough.
func TestTheAuditLogMustBeARegularFile(t *testing.T) {
	_, _, err := newAt(t, "/dev/null")
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("want /dev/null refused as not a regular file, got %v", err)
	}
}

// A FIFO with no reader would block the open for ever.
func TestAFIFOAuditLogDoesNotHang(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := newAt(t, path); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a FIFO was accepted as the audit log")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("opening a FIFO with no reader hung")
	}
}
