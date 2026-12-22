package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// breakAudit puts a directory where the audit file is, so every write fails.
func (h *harness) breakAudit() {
	h.t.Helper()
	if err := os.Remove(h.audit); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Mkdir(h.audit, 0o700); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) fixAudit() {
	h.t.Helper()
	if err := os.Remove(h.audit); err != nil {
		h.t.Fatal(err)
	}
}

// Nothing above read runs without its record. A read has already happened by
// the time its entry is written, so it is answered, and the answer says the
// record is missing.
func TestTheAuditLogFailsClosed(t *testing.T) {
	t.Run("no proposal without a record", func(t *testing.T) {
		h := newHarness(t, capability.RiskWrite)
		h.breakAudit()
		h.deliver(message(alice, aliceDM, "/restart nginx"))

		sent := h.tg.sentMessages()
		if len(sent) != 1 || sent[0].Markup != nil || !strings.Contains(sent[0].Text, "Not proposed: the audit log cannot be written") {
			t.Fatalf("want a refusal to propose, got %+v", sent)
		}
	})

	t.Run("no run without a record", func(t *testing.T) {
		h := newHarness(t, capability.RiskWrite)
		h.deliver(message(alice, aliceDM, "/restart nginx"))
		prop, id := h.proposal()

		h.breakAudit()
		h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
		if runs := h.tools.executed(); len(runs) != 0 {
			t.Fatal("ran with the audit log down")
		}
		sent := h.tg.sentMessages()
		if last := sent[len(sent)-1]; !strings.Contains(last.Text, "Not run") || !strings.Contains(last.Text, "still waiting") {
			t.Errorf("not told why: %q", last.Text)
		}

		// Once it can be written again, the same proposal still works.
		h.fixAudit()
		h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
		if runs := h.tools.executed(); len(runs) != 1 {
			t.Fatalf("want 1 run once the log is back, got %d", len(runs))
		}
	})

	t.Run("no first confirmation without a record", func(t *testing.T) {
		h := newHarness(t, capability.RiskDestructive)
		h.deliver(message(alice, aliceDM, "/stop nginx"))
		prop, id := h.proposal()
		h.breakAudit()
		h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
		if edits := h.tg.editedMessages(); len(edits) != 0 {
			t.Fatalf("moved to Confirm with the audit log down: %+v", edits)
		}
	})

	t.Run("a read is answered and says so", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		h.breakAudit()
		h.deliver(message(alice, aliceDM, "/status"))
		sent := h.tg.sentMessages()
		if len(sent) != 1 || !strings.Contains(sent[0].Text, "up 4d") || !strings.Contains(sent[0].Text, "not written to the audit log") {
			t.Fatalf("got %+v", sent)
		}
	})
}

func TestTheAuditLogRotates(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.bot.audit.file.MaxBytes = 1000
	for i := 0; i < 20; i++ {
		h.deliver(message(alice, aliceDM, "/help"))
	}
	cur, err := os.Stat(h.audit)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(h.audit + ".1")
	if err != nil {
		t.Fatalf("no rotated file: %v", err)
	}
	if cur.Size() > 1000 || old.Size() > 1000 || old.Size() == 0 {
		t.Errorf("sizes %d and %d, cap 1000", cur.Size(), old.Size())
	}
	if _, err := os.Stat(h.audit + ".2"); err == nil {
		t.Error("kept more than one old file")
	}
	if runtime.GOOS != "windows" && cur.Mode().Perm() != 0o600 {
		t.Errorf("the new file is %04o", cur.Mode().Perm())
	}
}

func newAt(t *testing.T, path string) (*Bot, *syncBuffer, error) {
	t.Helper()
	h := newHarness(t, capability.RiskRead)
	log := &syncBuffer{}
	b, err := New(Options{Token: testToken, APIURL: h.tg.srv.URL, AllowedUsers: []int64{alice}, Tools: h.tools, AuditPath: path, Log: log})
	return b, log, err
}

// The audit log is written by a long-running process, often as root. A
// symlink at its path must not make it append to, or chmod, what the link
// names.
func TestTheAuditLogDoesNotFollowASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symlink needs a privilege on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "audit.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	_, _, err := newAt(t, link)
	if err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("want a refusal naming the symlink, got %v", err)
	}
	info, _ := os.Stat(target)
	if got := mustRead(t, target); got != "keep\n" || info.Mode().Perm() != 0o644 {
		t.Errorf("the link's target was touched: %q %04o", got, info.Mode().Perm())
	}

	// A dangling link is refused too, rather than created through.
	dangling := filepath.Join(dir, "dangling.jsonl")
	if err := os.Symlink(filepath.Join(dir, "nothing-here"), dangling); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newAt(t, dangling); err == nil {
		t.Fatal("a dangling symlink was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "nothing-here")); err == nil {
		t.Error("a file was created through a dangling symlink")
	}
}

// homebutler sets the mode of a file it creates, and no other. A looser file
// that was already there is reported, not changed.
func TestAnExistingAuditLogKeepsItsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	_, log, err := newAt(t, path)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o644 {
		t.Errorf("a file homebutler did not create was chmodded to %04o", info.Mode().Perm())
	}
	if !strings.Contains(log.String(), "chmod 600 "+path) {
		t.Errorf("the open mode was not reported: %s", log.String())
	}
}

// A power cut can leave half an entry with no line break. The next one was
// appended to it, so neither could be read, and the entry written before an
// approved call runs is the one that must not be lost.
func TestATornEntryDoesNotTakeTheNextWithIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := openAudit(path, time.Now, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"time":"2026-`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.writeSynced(Entry{Tool: "docker_restart", Decision: DecisionApproved, Result: "running"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	var e Entry
	if len(lines) != 2 || json.Unmarshal([]byte(lines[len(lines)-1]), &e) != nil || e.Tool != "docker_restart" {
		t.Errorf("the entry is not on a line of its own:\n%s", b)
	}

	// Still fails closed: a short write is an error, and leaves the file as
	// it was, torn line and all.
	if err := os.WriteFile(path, []byte(`{"time":"2026-`), 0o600); err != nil {
		t.Fatal(err)
	}
	a.file.Write = func(f *os.File, b []byte) (int, error) { return f.Write(b[:5]) }
	if err := a.writeSynced(Entry{Tool: "docker_restart", Decision: DecisionApproved}); err == nil {
		t.Error("a short write was not an error")
	}
	if b, _ := os.ReadFile(path); string(b) != `{"time":"2026-` {
		t.Errorf("the partial entry was left behind: %q", b)
	}
}

// A log somebody made write-only still takes entries, as it always has.
func TestAWriteOnlyAuditLogStillWorks(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file this user cannot read")
	}
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o200); err != nil {
		t.Fatal(err)
	}
	a, err := openAudit(path, time.Now, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.writeSynced(Entry{Tool: "docker_restart", Decision: DecisionApproved}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Count(string(b), "\n") != 2 {
		t.Errorf("%q", b)
	}
}
