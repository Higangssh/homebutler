package chat

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// What Telegram was holding when the chat started is skipped by offset, with
// one audit line saying how much, and nothing in it reaches a handler. A
// /restart typed while homebutler was down does not come back as a proposal,
// and whether it does no longer depends on this machine's clock.
func TestTheBacklogAtStartIsSkipped(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.push(message(alice, aliceDM, "/restart nginx"))
	h.push(message(stranger, stranger, "something private"))
	last := h.push(message(alice, aliceDM, "/status"))

	stop := h.running()
	h.push(message(alice, aliceDM, "/help"))
	waitFor(t, func() bool { return len(h.tg.sentMessages()) == 1 })
	stop()

	sent := h.tg.sentMessages()
	if !strings.Contains(sent[0].Text, "/restart <container>") {
		t.Fatalf("answered something other than /help: %+v", sent)
	}
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("the backlog ran: %+v", runs)
	}
	entries := h.entries()
	if len(entries) < 1 || entries[0].Decision != DecisionSkipped ||
		entries[0].Result != "3 update(s) waiting from before the chat started" || entries[0].Command != "" {
		t.Fatalf("want one skipped line counting the backlog first, got %+v", entries)
	}
	if strings.Contains(mustRead(t, h.audit), "something private") {
		t.Error("backlog text reached the audit log")
	}
	h.tg.mu.Lock()
	defer h.tg.mu.Unlock()
	confirmed := false
	for _, o := range h.tg.offsets {
		if o == last+1 {
			confirmed = true
		}
	}
	if !confirmed {
		t.Errorf("never asked past the backlog: offsets %v", h.tg.offsets)
	}
}

// An empty backlog is not worth a line.
func TestNoBacklogNoLine(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	stop := h.running()
	stop()
	if raw := mustRead(t, h.audit); raw != "" {
		t.Errorf("an empty start wrote %q", raw)
	}
}

// A command that waited behind a slow one is still answered: once the chat
// is running, lateness is not a reason to drop anything.
func TestALateUpdateIsStillAnswered(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.clock.Advance(time.Hour)
	h.bot.handleBatch(t.Context(), raws(t, event(1, "/status")))
	if n := len(h.tools.executed()); n != 1 {
		t.Fatalf("a late /status was not answered")
	}
}

func handledTexts(h *harness) int { return len(h.tg.sentMessages()) }

// The sequences the second review crafted against the offset logic.
func TestCraftedUpdateSequences(t *testing.T) {
	t.Run("an old ID beside a new one is still handled", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		h.bot.offset = 902
		h.bot.handleBatch(t.Context(), raws(t, event(5, "/help"), event(950, "/help")))
		if n := handledTexts(h); n != 2 {
			t.Errorf("handled %d of [5, 950] at offset 902", n)
		}
		if h.bot.offset != 951 {
			t.Errorf("offset %d, want 951", h.bot.offset)
		}
	})

	t.Run("IDs that start again are followed down", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		h.bot.offset = 900000
		h.bot.handleBatch(t.Context(), raws(t, event(5, "/help"), event(6, "/help")))
		if n := handledTexts(h); n != 2 || h.bot.offset != 7 {
			t.Errorf("handled %d, offset %d; want 2 and 7", n, h.bot.offset)
		}
	})

	t.Run("a reused ID carrying a new event is handled", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		h.bot.handleBatch(t.Context(), raws(t, event(7, "/help")))
		reused := event(8, "/help")
		reused.UpdateID = 7
		h.bot.handleBatch(t.Context(), raws(t, reused))
		if n := handledTexts(h); n != 2 {
			t.Errorf("a new message under a seen update_id was dropped: %d answers", n)
		}
	})

	t.Run("an event served again after many others is not handled twice", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		first := event(1, "/help")
		h.bot.handleBatch(t.Context(), raws(t, first))
		var many []any
		for i := int64(2); i <= 1200; i++ {
			many = append(many, event(i, "/help"))
		}
		h.bot.handleBatch(t.Context(), raws(t, many...))
		before := handledTexts(h)
		h.bot.handleBatch(t.Context(), raws(t, first))
		if handledTexts(h) != before {
			t.Error("an event re-served after 1199 others was handled again")
		}
	})

	t.Run("a button press served again is not answered twice", func(t *testing.T) {
		h := newHarness(t, capability.RiskWrite)
		h.deliver(message(alice, aliceDM, "/restart nginx"))
		prop, id := h.proposal()
		p := press(alice, aliceDM, prop.MessageID, "approve:"+id)
		p.CallbackQuery.ID = "press-1"
		p.UpdateID = 10
		h.bot.handleBatch(t.Context(), raws(t, p))
		p.UpdateID = 11
		h.bot.handleBatch(t.Context(), raws(t, p))
		if n := len(h.tg.callbackAnswers()); n != 1 {
			t.Errorf("one press answered %d times", n)
		}
	})

	t.Run("the largest update_id does not overflow", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		top := event(1, "/help")
		top.UpdateID = math.MaxInt64
		h.bot.handleBatch(t.Context(), raws(t, top))
		if h.bot.offset != math.MaxInt64 {
			t.Fatalf("offset %d after update_id MaxInt64", h.bot.offset)
		}
		if progressed := h.bot.handleBatch(t.Context(), raws(t, top)); progressed {
			t.Error("serving it again counted as progress")
		}
		if n := handledTexts(h); n != 1 {
			t.Errorf("handled %d times", n)
		}
	})
}

// The dedupe window forgets after a fixed time rather than a fixed count,
// and forgets only what is old.
func TestTheWindowForgetsByTime(t *testing.T) {
	w := newWindow(time.Minute)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if w.recent("a", t0) {
		t.Fatal("a new key was recent")
	}
	if !w.recent("a", t0.Add(59*time.Second)) {
		t.Fatal("a key 59s old was forgotten")
	}
	w.recent("b", t0.Add(30*time.Second))
	if w.recent("a", t0.Add(61*time.Second)) {
		t.Fatal("a key 61s old was still recent")
	}
	if !w.recent("b", t0.Add(61*time.Second)) {
		t.Fatal("forgetting a also forgot b")
	}
	w.recent("c", t0.Add(10*time.Minute))
	if len(w.at) != 1 || len(w.order) != 1 {
		t.Errorf("old keys kept: %d in the map, %d in order", len(w.at), len(w.order))
	}
}

// A write cut short leaves no half line: the next entry starts clean, and
// the call it was for does not run.
func TestAShortWriteIsTakenBack(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()
	before := mustRead(t, h.audit)

	h.bot.audit.file.Write = func(f *os.File, b []byte) (int, error) {
		n, _ := f.Write(b[:len(b)/2])
		return n, errors.New("disk full")
	}
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("ran after its audit line failed")
	}
	if got := mustRead(t, h.audit); got != before {
		t.Fatalf("the partial line was left:\n%s", strings.TrimPrefix(got, before))
	}

	h.bot.audit.file.Write = func(f *os.File, b []byte) (int, error) { return f.Write(b) }
	h.deliver(message(alice, aliceDM, "/status"))
	for _, line := range strings.Split(strings.TrimSpace(mustRead(t, h.audit)), "\n") {
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("a corrupt line: %q", line)
		}
	}
}

// The line an approved call waits on is on disk before the call runs. The
// others are not synced.
func TestTheRunningLineIsSyncedBeforeTheCall(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	var synced []string
	restarts := func() int {
		n := 0
		for _, c := range h.tools.executed() {
			if c.Tool == "docker_restart" {
				n++
			}
		}
		return n
	}
	h.bot.audit.file.Sync = func(f *os.File) error {
		synced = append(synced, "sync")
		if restarts() != 0 {
			t.Error("synced after the call ran")
		}
		return f.Sync()
	}
	h.deliver(message(alice, aliceDM, "/status"))
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if len(synced) != 1 {
		t.Errorf("want one sync, for the running line; got %d", len(synced))
	}

	h.bot.audit.file.Sync = func(*os.File) error { return errors.New("sync failed") }
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id = h.proposal()
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if n := len(h.tools.executed()); n != 2 {
		// /status and the first restart only.
		t.Errorf("ran after its line could not be synced: %d runs", n)
	}
}

// A call that panics after it was approved does not leave its proposal with
// live buttons: the message says what happened.
func TestAPanicInAnApprovedCallSettlesTheProposal(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tools.panicOn = "docker_restart"
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))

	edits := h.tg.editedMessages()
	if len(edits) != 1 || !strings.Contains(edits[0].Text, "internal error") {
		t.Fatalf("the proposal was not settled: %+v", edits)
	}
	if kb := edits[0].Markup; kb == nil || len(kb.InlineKeyboard) != 0 {
		t.Errorf("buttons left on: %+v", kb)
	}
	if e := h.lastEntry(); e.Decision != DecisionError {
		t.Errorf("the panic was not recorded as an error: %+v", e)
	}
}
