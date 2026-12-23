package chat

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// Nobody is asked to approve a call that could never run: a server the config
// does not name is refused before anything is proposed.
func TestAServerIsCheckedBeforeItIsProposed(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)

	h.deliver(message(alice, aliceDM, "/restart nginx nosuch"))
	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].Markup != nil || !strings.Contains(sent[0].Text, `server "nosuch" not found in config`) {
		t.Fatalf("want a refusal naming the server, got %+v", sent)
	}
	if e := h.lastEntry(); e.Decision != DecisionRefused {
		t.Errorf("audited as %+v", e)
	}

	h.deliver(message(alice, aliceDM, "/restart nginx rpi5"))
	prop, _ := h.proposal()
	if !strings.Contains(prop.Text, `server = "rpi5"`) {
		t.Errorf("a configured server was not proposed: %q", prop.Text)
	}
}

// Prepare lets an unknown name through, because MCP answers it with
// executeTool's error. The chat refuses it before proposing.
func TestAnUnknownToolIsRefusedBeforeItIsProposed(t *testing.T) {
	h := newHarness(t, capability.RiskDestructive)
	m := message(alice, aliceDM, "/x")
	h.bot.request(t.Context(), m.Message, "/x", "no_such_tool", nil, nil)

	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].Markup != nil || !strings.Contains(sent[0].Text, "unknown tool: no_such_tool") {
		t.Fatalf("want a refusal, got %+v", sent)
	}
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("an unknown tool ran")
	}
}

// What a person approves is what runs, so the proposal has to read as what
// runs: no line breaks that were not there, no text reordered by a bidi
// override, no invisible characters inside a name.
func TestControlAndFormattingCharactersAreRefused(t *testing.T) {
	for name, text := range map[string]string{
		"right-to-left override": "/restart nginx rpi5\u202e",
		"isolate":                "/restart nginx \u2066rpi5\u2069",
		"zero width":             "/restart nginx rp\u200bi5",
		"line separator":         "/restart nginx rpi5\u2028Risk: read",
		"control":                "/restart nginx rpi5\x1b[2J",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, capability.RiskWrite)
			h.deliver(message(alice, aliceDM, text))
			sent := h.tg.sentMessages()
			if len(sent) != 1 || sent[0].Markup != nil || !strings.Contains(sent[0].Text, "control or formatting characters") {
				t.Fatalf("want a refusal, got %+v", sent)
			}
			e := h.lastEntry()
			if e.Decision != DecisionRefused || !displaySafe(e.Command) {
				t.Errorf("audited as %+v; the command must be recorded escaped", e)
			}
		})
	}
	if !argsSafe(map[string]any{"a": []any{"ok", map[string]any{"b": "fine"}}}) || argsSafe(map[string]any{"a": []any{"x\u202e"}}) {
		t.Error("argsSafe does not look inside nested arguments")
	}
}

func TestARequestTooLongToShowIsRefused(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart "+strings.Repeat("a", maxCommandRunes)))
	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].Markup != nil || !strings.Contains(sent[0].Text, "longer than a proposal can show") {
		t.Fatalf("want a refusal, got %+v", sent)
	}
}

// The largest proposal the caps allow still fits a message whole, so the
// Risk line and who may answer are never what gets cut.
func TestTheLargestProposalFitsWhole(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	p := &approval{
		call: mcp.Call{Tool: "proxmox_guest_shutdown", Risk: capability.RiskDestructive,
			Args: map[string]any{"x": strings.Repeat("\U0001F433", maxArgsBytes/4)}},
		command: strings.Repeat("\U0001F433", maxCommandRunes),
		userID:  9223372036854775807,
	}
	// Its longest form: the second confirmation of a destructive call.
	markup := h.bot.secondStep(p)
	if fitHTML(markup) != markup {
		t.Fatalf("the largest proposal was cut (%d UTF-16 units)", visibleLen(markup))
	}
	text := plainText(markup)
	if !strings.Contains(text, "Risk: destructive") || !strings.Contains(text, "Only they can answer") {
		t.Error("a line is missing")
	}
}

// Moving a destructive proposal to Confirm is an edit. If the edit fails the
// stage does not advance: the message still shows Approve and Decline, and
// both still work, rather than a stage waiting for a button nobody can see.
func TestAFailedConfirmationEditLeavesTheProposalUsable(t *testing.T) {
	h := newHarness(t, capability.RiskDestructive)
	h.deliver(message(alice, aliceDM, "/stop nginx"))
	prop, id := h.proposal()

	h.tg.failEdits = true
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if h.bot.approvals.m[id].stage != 1 {
		t.Fatal("the stage advanced without the Confirm button on screen")
	}
	answers := h.tg.callbackAnswers()
	if last := answers[len(answers)-1]; !strings.Contains(last["text"].(string), "Press Approve again") {
		t.Errorf("not told what to do: %v", last)
	}
	h.deliver(press(alice, aliceDM, prop.MessageID, "confirm:"+id))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("confirmed without the second step being shown")
	}

	h.tg.failEdits = false
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	h.deliver(press(alice, aliceDM, prop.MessageID, "confirm:"+id))
	if runs := h.tools.executed(); len(runs) != 1 {
		t.Fatalf("want 1 run once the edit works, got %d", len(runs))
	}
}

// An outcome whose edit fails is sent as a message of its own.
func TestAnOutcomeIsSentWhenItCannotBeEditedIn(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()
	h.tg.failEdits = true
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	sent := h.tg.sentMessages()
	if last := sent[len(sent)-1]; !strings.Contains(last.Text, "Approved by 1001.\n✅ Restarted nginx.") {
		t.Errorf("the outcome was not sent: %q", last.Text)
	}
}
