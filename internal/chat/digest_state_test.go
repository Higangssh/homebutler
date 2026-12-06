package chat

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A symbolic link at digest.json is not followed: a planted file elsewhere
// cannot say a digest was sent. Nothing is sent while it is there, and the
// log says why.
func TestDigestStateThroughASymlinkIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	h := digestHarness(t, 8, 30)
	planted := filepath.Join(t.TempDir(), "planted.json")
	if err := os.WriteFile(planted, []byte(`{"slot":"2099-01-01T08:30:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(h.bot.digestPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(planted, h.bot.digestPath); err != nil {
		t.Fatal(err)
	}
	if h.bot.digestTick(t.Context()) {
		t.Fatal("a digest was sent through a symlinked state")
	}
	if !strings.Contains(h.log.String(), "symbolic link") {
		t.Errorf("log: %s", h.log.String())
	}
}

// A FIFO at digest.json does not hang the digest, or the chat's stop.
func TestDigestStateFIFODoesNotHang(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no FIFOs on Windows")
	}
	h := digestHarness(t, 8, 30)
	if err := os.MkdirAll(filepath.Dir(h.bot.digestPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(h.bot.digestPath, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() { done <- h.bot.digestTick(t.Context()) }()
	select {
	case sent := <-done:
		if sent {
			t.Fatal("a digest was sent with a FIFO for its state")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reading the digest state blocked on a FIFO")
	}
	if !strings.Contains(h.log.String(), "not a regular file") {
		t.Errorf("log: %s", h.log.String())
	}
}

// A slot that has not come yet is not trusted to silence the digest until
// then: it is said in the log, and today's digest goes out.
func TestDigestStateInTheFutureIsIgnoredAndSaid(t *testing.T) {
	h := digestHarness(t, 8, 30)
	if err := h.bot.saveSlot(time.Date(2099, 1, 1, 8, 30, 0, 0, time.UTC), nil); err != nil {
		t.Fatal(err)
	}
	if !h.bot.digestTick(t.Context()) || len(h.digests()) != 1 {
		t.Fatal("a slot in the future silenced the digest")
	}
	if !strings.Contains(h.log.String(), "which has not come yet; it does not stop the digests before it") {
		t.Errorf("log: %s", h.log.String())
	}
	if h.bot.digestTick(t.Context()) {
		t.Fatal("sent twice after replacing the future slot")
	}
}
