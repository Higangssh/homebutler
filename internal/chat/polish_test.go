package chat

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/watch"
)

func named(u tgUpdate, first, last, username string) tgUpdate {
	switch {
	case u.Message != nil:
		u.Message.From.FirstName, u.Message.From.LastName, u.Message.From.Username = first, last, username
	case u.CallbackQuery != nil:
		u.CallbackQuery.From.FirstName, u.CallbackQuery.From.LastName, u.CallbackQuery.From.Username = first, last, username
	}
	return u
}

// A proposal and its outcome name the person, not their user ID, and say
// what the restart did in a sentence rather than as JSON.
func TestProposalNamesThePersonAndSaysWhatRan(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(named(message(alice, aliceDM, "/restart nginx"), "Alice", "Kim", "alice"))
	p, id := h.proposal()
	if !strings.Contains(p.Text, "👤 Asked by: Alice Kim (@alice) with /restart nginx") || strings.Contains(p.Text, "1001") {
		t.Fatalf("proposal:\n%s", p.Text)
	}
	// The call is set in monospace line by line, not in a block: Telegram's
	// apps label a block with a guessed language, and one read as Lua.
	if strings.Contains(p.HTML, "<pre") || !strings.Contains(p.HTML, "<b>Approve docker_restart?</b>\n\n<code>  name = \"nginx\"</code>\n") {
		t.Fatalf("proposal markup:\n%s", p.HTML)
	}
	h.deliver(named(press(alice, aliceDM, p.MessageID, callbackData(actionApprove, id)), "Alice", "Kim", "alice"))
	edits := h.tg.editedMessages()
	last := edits[len(edits)-1].Text
	if strings.Contains(last, "Only they can answer") {
		t.Errorf("an answered proposal still asks for an answer:\n%s", last)
	}
	if !strings.Contains(last, "Approved by Alice Kim (@alice).\n✅ Restarted nginx.") || strings.Contains(last, `"status"`) {
		t.Fatalf("outcome:\n%s", last)
	}
}

// A name is whatever the person typed into Telegram: markup reads as
// typed, a direction override is shown by code point, and a username that
// is not one Telegram allows is left out.
func TestAHostileNameIsShownAsTyped(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(named(message(alice, aliceDM, "/restart nginx"), "<b>Bob</b>\u202e & co", "", "bad name<i>"))
	p, _ := h.proposal()
	if !strings.Contains(p.Text, "Asked by: <b>Bob</b>\\u202e & co with") || strings.Contains(p.Text, "@") {
		t.Fatalf("proposal:\n%s\n%s", p.Text, p.HTML)
	}
}

func TestOutcomeText(t *testing.T) {
	ok := plainText(outcomeText("docker_restart", map[string]any{"action": "restart", "container": "web", "status": "ok"}, nil))
	if ok != "✅ Restarted web." {
		t.Errorf("%q", ok)
	}
	failed := plainText(outcomeText("docker_restart", nil, errors.New("failed to restart web: no such container")))
	if failed != "❌ Restart failed: failed to restart web: no such container" {
		t.Errorf("%q", failed)
	}
	other := plainText(outcomeText("backup_create", map[string]any{"archive": "x.tar.gz"}, nil))
	if !strings.Contains(other, `"archive": "x.tar.gz"`) {
		t.Errorf("%q", other)
	}
}

// A container name with markup in it, from the watcher, reads as typed.
func TestAnAlertForAContainerNamedInMarkupReadsAsTyped(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	inc := watch.Incident{Container: `a<b>&</b>c`, Kind: watch.KindDocker, DetectedAt: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	h.sendAlert(inc, alertRestart)
	a := h.alertMessages()
	if len(a) != 1 || !strings.HasPrefix(a[0].Text, "🔴 a<b>&</b>c crashed") {
		t.Fatalf("alert: %+v", a)
	}
}

// What a model says is escaped whole, in an alert and in an answer.
func TestModelMarkupReadsAsTyped(t *testing.T) {
	const words = `<b>bold</b> & <a href="https://evil.example">tap here</a> <pre>`
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, say(words), say(words))
	h.sendAlert(demoIncident(), alertRestart)
	if text := h.alertMessages()[0].Text; !strings.Contains(text, words) {
		t.Errorf("alert:\n%s", text)
	}
	h.deliver(message(alice, aliceDM, "how is it going?"))
	if text := h.lastAnswer(); text != words {
		t.Errorf("answer: %q", text)
	}
}

// When nothing was compared, the alert says so once: the note.
func TestAnAlertWithNothingComparedSaysItOnce(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	const note = "No report snapshot exists here, so there is nothing to compare this incident with."
	h.tools.answers = map[string]any{"incident_context": map[string]any{"compared": false, "note": note}}
	h.sendAlert(demoIncident(), alertRestart)
	text := h.alertMessages()[0].Text
	if strings.Count(text, "compare") != 1 || !strings.Contains(text, note) {
		t.Fatalf("alert:\n%s", text)
	}
}

// The first digest covers the last 24 hours and says so, rather than a
// last digest that was never sent.
func TestTheFirstDigestSaysTheLast24Hours(t *testing.T) {
	h := digestHarness(t, 8, 30)
	h.bot.digestTick(t.Context())
	text := h.digests()[0].Text
	if !strings.Contains(text, "the last 24 hours") || strings.Contains(text, "since") && strings.Contains(text, "since the last digest") {
		t.Fatalf("digest:\n%s", text)
	}
}

// No baseline yet is said once, by doctor, not again under Changed.
func TestADigestWithNoBaselineSaysItOnce(t *testing.T) {
	h := digestHarness(t, 8, 30)
	h.tools.answers = map[string]any{
		"report": map[string]any{"server_name": "pi", "is_baseline": true},
		"doctor": map[string]any{"status": "warn", "findings": []map[string]any{
			{"severity": "warn", "category": "report", "title": "No report baseline yet"},
		}},
	}
	h.bot.digestTick(t.Context())
	text := h.digests()[0].Text
	if !strings.Contains(text, "No report baseline yet") || strings.Contains(text, "No saved report to compare with yet") {
		t.Fatalf("digest:\n%s", text)
	}
}

// Anything sent is cut to fit once its markup is parsed, whatever wrote it:
// an answer longer than a message is cut, and still parses.
func TestEveryMessageIsCutToFit(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskRead, false, say(strings.Repeat("a < b & c ", 1000)))
	h.deliver(message(alice, aliceDM, "say a lot"))
	text := h.lastAnswer()
	if utf16Len(h.lastText()) > telegramMaxText || !strings.HasSuffix(text, truncatedNote) {
		t.Fatalf("%d characters, cut %v", utf16Len(text), strings.HasSuffix(text, truncatedNote))
	}
}

// A long log keeps its newest lines, in one block.
func TestLogsKeepTheirEnd(t *testing.T) {
	var lines []string
	for i := range 2000 {
		lines = append(lines, fmt.Sprintf("line %04d <tag> & more", i))
	}
	out := renderLogs(map[string]any{"container": "web", "logs": strings.Join(lines, "\n")})
	text, err := parseTelegramHTML(string(out))
	if err != nil || utf16Len(text) > telegramMaxText {
		t.Fatalf("%v, %d characters", err, utf16Len(text))
	}
	if !strings.HasSuffix(text, "line 1999 <tag> & more") || strings.Contains(text, "line 0000") {
		t.Errorf("the end was not kept:\n%s", text[len(text)-200:])
	}
}

// A proposal opened from an alert names the person who tapped Restart.
func TestAnAlertProposalNamesWhoTapped(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.sendAlert(demoIncident(), alertRestart)
	a := h.alertMessages()[0]
	h.deliver(named(press(alice, aliceDM, a.MessageID, button(t, a, "Restart")), "Alice", "", "alice"))
	if p, _ := h.proposal(); !strings.Contains(p.Text, "Asked by: Alice (@alice) with the Restart button") {
		t.Fatalf("proposal:\n%s", p.Text)
	}
}
