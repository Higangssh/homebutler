package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// The chat answers in private chats only. In a group every member sees the
// answers and the proposals, so nothing is run there and nothing is said, even
// to someone on the list, and what was said is not written down.
func TestGroupsAndChannelsAreIgnored(t *testing.T) {
	h := newHarness(t, capability.RiskDestructive)

	for _, kind := range []string{"group", "supergroup", "channel"} {
		m := message(alice, group, "/restart nginx")
		m.Message.Chat.Type = kind
		h.deliver(m)
		m = message(stranger, group, "a secret someone said in the group")
		m.Message.Chat.Type = kind
		h.deliver(m)
	}
	// A channel post has no sender at all.
	h.deliver(tgUpdate{Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: -77, Type: "channel"}, Text: "/status"}})
	// A button pressed under a message in a group.
	h.deliver(press(alice, group, 5, "approve:0000000000000000"))

	if sent := h.tg.sentMessages(); len(sent) != 0 {
		t.Fatalf("answered in a group: %+v", sent)
	}
	if answers := h.tg.callbackAnswers(); len(answers) != 0 {
		t.Fatalf("answered a button in a group: %v", answers)
	}
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("ran a tool for a group: %+v", runs)
	}
	entries := h.entries()
	// One line per chat per minute: the group, and the channel.
	if len(entries) != 2 {
		t.Fatalf("want one noted line per chat, got %+v", entries)
	}
	for _, e := range entries {
		if e.Decision != DecisionIgnored || e.Command != "" || e.UserID != 0 || e.ChatID != 0 {
			t.Errorf("a group update was recorded with more than that it happened: %+v", e)
		}
	}
	raw := mustRead(t, h.audit)
	if strings.Contains(raw, "secret") || strings.Contains(raw, "nginx") {
		t.Errorf("group text reached the audit log:\n%s", raw)
	}
}

func TestAMessageWithNoTextGetsNoReply(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.deliver(message(alice, aliceDM, ""))
	if sent := h.tg.sentMessages(); len(sent) != 0 {
		t.Fatalf("a photo was answered: %+v", sent)
	}
	if e := h.lastEntry(); e.Decision != DecisionIgnored || e.Error != "no text" {
		t.Errorf("audited as %+v", e)
	}
}

func raws(t *testing.T, updates ...any) []json.RawMessage {
	t.Helper()
	var out []json.RawMessage
	for _, u := range updates {
		switch v := u.(type) {
		case string:
			out = append(out, json.RawMessage(v))
		default:
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, b)
		}
	}
	return out
}

// event is a message with its own message ID, so two of them are two events.
func event(id int64, text string) tgUpdate {
	u := message(alice, aliceDM, text)
	u.Message.MessageID = id
	u.UpdateID = id
	return u
}

// One update that does not decode is stepped past and recorded; the nine
// beside it are handled. Decoding the batch as a whole used to fail on it,
// and the same batch came back on every poll.
func TestAnUndecodableUpdateDoesNotBlockTheBatch(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	var batch []any
	for i := int64(1); i <= 10; i++ {
		if i == 4 {
			batch = append(batch, `{"update_id":4,"message":"not a message"}`)
			continue
		}
		batch = append(batch, event(i, "/help"))
	}

	if !h.bot.handleBatch(t.Context(), raws(t, batch...)) {
		t.Fatal("the batch made no progress")
	}
	if h.bot.offset != 11 {
		t.Errorf("offset %d, want 11", h.bot.offset)
	}
	if n := len(h.tg.sentMessages()); n != 9 {
		t.Errorf("want 9 answers, got %d", n)
	}
	var skipped []Entry
	for _, e := range h.entries() {
		if e.Decision == DecisionSkipped {
			skipped = append(skipped, e)
		}
	}
	if len(skipped) != 1 || skipped[0].UpdateID != 4 {
		t.Errorf("want update 4 recorded as skipped, got %+v", skipped)
	}

	// An update_id written as a string is still read.
	h.bot.handleBatch(t.Context(), raws(t, `{"update_id":"11","message":7}`))
	if h.bot.offset != 12 {
		t.Errorf("a string update_id was not stepped past: offset %d", h.bot.offset)
	}
}

// A server that keeps serving the same update makes no progress. That is
// backed off from, not asked again at once for ever.
func TestNoProgressBacksOff(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.tg.replay = true
	stop := h.running()
	h.push(message(alice, aliceDM, "/status"))
	time.Sleep(400 * time.Millisecond)
	stop()

	polls := h.longPolls()
	// 10ms doubling to 40ms is about a dozen polls in 400ms; a spin is
	// thousands.
	if polls > 25 {
		t.Errorf("%d polls in 400ms: the loop spun", polls)
	}
	if n := len(h.tools.executed()); n != 1 {
		t.Errorf("the same update ran %d times", n)
	}
}

// Cancelled in the middle of a batch: what was not handled is not confirmed
// away, so the next process gets it.
func TestStoppingMidBatchLeavesTheRestUnconfirmed(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.bot.offset, h.bot.confirmed = 1, 1
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	h.bot.handleBatch(ctx, raws(t, event(1, "/help"), event(2, "/help")))

	if h.bot.offset != 1 {
		t.Errorf("offset moved to %d past updates that were not handled", h.bot.offset)
	}
	if n := len(h.tg.sentMessages()); n != 0 {
		t.Errorf("handled %d updates after the cancel", n)
	}
	h.bot.stop()
	h.tg.mu.Lock()
	defer h.tg.mu.Unlock()
	if len(h.tg.offsets) != 0 {
		t.Errorf("confirmed offsets %v with nothing handled", h.tg.offsets)
	}
}

// A proposal still waiting when the chat stops is edited to say so, and
// recorded as expired, rather than left with buttons that will answer
// "nothing is waiting" after the restart.
func TestPendingProposalsExpireWhenTheChatStops(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()

	h.bot.stop()

	edits := h.tg.editedMessages()
	if len(edits) != 1 || edits[0].MessageID != prop.MessageID || !strings.Contains(edits[0].Text, "the chat stopped") {
		t.Fatalf("edits: %+v", edits)
	}
	if kb := edits[0].Markup; kb == nil || len(kb.InlineKeyboard) != 0 {
		t.Errorf("buttons left on: %+v", kb)
	}
	if e := h.lastEntry(); e.Decision != DecisionExpired || e.Approval != id || e.Error != "the chat stopped" {
		t.Errorf("audited as %+v", e)
	}
}

// A panic handling one update is contained to it: recorded, answered
// briefly, and the update after it is still handled. The offset is already
// past it, so it cannot become a crash on every poll.
func TestAPanicIsContainedToItsUpdate(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.tools.panicOn = "system_status"

	h.bot.handleBatch(t.Context(), raws(t, event(1, "/status"), event(2, "/help")))

	if h.bot.offset != 3 {
		t.Errorf("offset %d, want 3", h.bot.offset)
	}
	sent := h.tg.sentMessages()
	if len(sent) != 2 || !strings.Contains(sent[0].Text, "Something went wrong") || !strings.Contains(sent[1].Text, "/restart") {
		t.Fatalf("answers: %+v", sent)
	}
	var found bool
	for _, e := range h.entries() {
		if e.Decision == DecisionError && e.UpdateID == 1 && strings.Contains(e.Error, "a tool fell over") {
			found = true
		}
	}
	if !found {
		t.Errorf("the panic was not recorded: %+v", h.entries())
	}
	if !strings.Contains(h.log.String(), "panic handling update 1") {
		t.Errorf("the panic was not logged: %s", h.log.String())
	}
}

func TestOnlyPrivateUpdatesReachHandlers(t *testing.T) {
	// The set of chat types Telegram sends, so a new one is a decision.
	for _, kind := range []string{"group", "supergroup", "channel", "", "something new"} {
		h := newHarness(t, capability.RiskRead)
		m := message(alice, aliceDM, "/status")
		m.Message.Chat.Type = kind
		h.deliver(m)
		if n := len(h.tools.executed()); n != 0 {
			t.Errorf("chat type %q ran a tool", kind)
		}
	}
}
