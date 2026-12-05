package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// A bot token is not who may use the chat: anyone can find a bot and message
// it. Someone not on the list gets no answer at all — not even a refusal,
// which would tell them the bot is alive and whose it is. The attempt is
// written down without what they wrote, and at most once a minute, so a
// stranger cannot fill the log.
func TestSomeoneNotOnTheListIsIgnoredAndAudited(t *testing.T) {
	h := newHarness(t, capability.RiskDestructive)

	for i := 0; i < 5; i++ {
		h.deliver(message(stranger, stranger, "/status"), message(stranger, stranger, "/restart nginx"))
	}

	if sent := h.tg.sentMessages(); len(sent) != 0 {
		t.Fatalf("a stranger got %d answers: %+v", len(sent), sent)
	}
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("a stranger ran %d tools", len(runs))
	}
	entries := h.entries()
	if len(entries) != 1 {
		t.Fatalf("ten messages in a minute want 1 audit entry, got %d: %+v", len(entries), entries)
	}
	e := entries[0]
	if e.UserID != stranger || e.Decision != DecisionRefused || !strings.Contains(e.Error, "allowed_users") {
		t.Errorf("audit entry does not record the refusal: %+v", e)
	}
	if e.Command != "" {
		t.Errorf("a stranger's text was kept: %q", e.Command)
	}

	h.clock.Advance(time.Minute)
	h.deliver(message(stranger, stranger, "/status"))
	if n := len(h.entries()); n != 2 {
		t.Errorf("a minute later the next attempt should be noted again; %d entries", n)
	}
}

func TestReadCommandsAnswerWithoutAsking(t *testing.T) {
	h := newHarness(t, capability.RiskRead)

	for _, cmd := range []string{"/status", "/report", "/changes", "/doctor", "/help"} {
		h.deliver(message(alice, aliceDM, cmd))
	}

	sent := h.tg.sentMessages()
	if len(sent) != 5 {
		t.Fatalf("want 5 answers, got %d", len(sent))
	}
	for _, m := range sent {
		if m.Markup != nil {
			t.Errorf("a read was proposed instead of answered: %q", m.Text)
		}
		if m.ParseMode != "" {
			t.Errorf("sent with parse_mode %q; tool output would need escaping", m.ParseMode)
		}
		if m.ChatID != aliceDM {
			t.Errorf("answered in chat %d, asked in %d", m.ChatID, aliceDM)
		}
	}
	if !strings.Contains(sent[0].Text, "Uptime") {
		t.Errorf("/status: %q", sent[0].Text)
	}
	if !strings.Contains(sent[1].Text, "Needs attention") || !strings.Contains(sent[1].Text, "vaultwarden") {
		t.Errorf("/report: %q", sent[1].Text)
	}
	if !strings.Contains(sent[2].Text, "Changed on") || strings.Contains(sent[2].Text, "Needs attention") {
		t.Errorf("/changes should carry only the changes: %q", sent[2].Text)
	}
	if !strings.Contains(sent[3].Text, "Doctor") {
		t.Errorf("/doctor: %q", sent[3].Text)
	}
	if !strings.Contains(sent[4].Text, "/restart") || !strings.Contains(sent[4].Text, "max_risk is read") {
		t.Errorf("/help: %q", sent[4].Text)
	}
	for _, e := range h.entries() {
		if e.Decision != DecisionAllowed || e.UserID != alice {
			t.Errorf("read not audited as allowed: %+v", e)
		}
	}
}

// /report never saves a snapshot, at any ceiling: a phone asking how things
// are should not move the baseline the nightly report compares against. Under
// write, report without no_save is a write and would have to be approved, so
// this is also the check that Prepare counts report with no_save as a read.
func TestReportNeverSavesASnapshot(t *testing.T) {
	for _, risk := range capability.Risks() {
		t.Run(string(risk), func(t *testing.T) {
			h := newHarness(t, risk)
			h.deliver(message(alice, aliceDM, "/report"), message(alice, aliceDM, "/changes"))

			runs := h.tools.executed()
			if len(runs) != 2 {
				t.Fatalf("want 2 runs without asking, got %d (sent %+v)", len(runs), h.tg.sentMessages())
			}
			for _, c := range runs {
				if c.Tool != "report" || c.Args["no_save"] != true {
					t.Errorf("report ran without no_save: %+v", c)
				}
				if c.Risk != capability.RiskRead {
					t.Errorf("report with no_save counted as %s", c.Risk)
				}
			}
		})
	}
}

func TestAboveMaxRiskIsRefusedWithTheReason(t *testing.T) {
	h := newHarness(t, capability.RiskRead)

	h.deliver(message(alice, aliceDM, "/restart nginx"))

	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("ran %d tools above the ceiling", len(runs))
	}
	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].Markup != nil {
		t.Fatalf("want one refusal with no buttons, got %+v", sent)
	}
	for _, want := range []string{"Refused", "docker_restart", "classed write", "chat.max_risk is read"} {
		if !strings.Contains(sent[0].Text, want) {
			t.Errorf("refusal %q does not say %q", sent[0].Text, want)
		}
	}
	e := h.lastEntry()
	if e.Decision != DecisionRefused || e.Tool != "docker_restart" || e.Risk != "write" {
		t.Errorf("refusal audited as %+v", e)
	}
}

// A destructive tool under a write ceiling is refused, not proposed.
func TestDestructiveUnderWriteIsRefused(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/stop nginx"))
	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].Markup != nil || !strings.Contains(sent[0].Text, "classed destructive") {
		t.Fatalf("want a refusal naming the class, got %+v", sent)
	}
}

// The argument rules are checked before anyone is asked, so nobody approves a
// call that could never run.
func TestAnInvalidNameIsRefusedBeforeItIsProposed(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart --help"))
	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].Markup != nil || !strings.Contains(sent[0].Text, "invalid container name") {
		t.Fatalf("want a refusal, got %+v", sent)
	}
	if h.lastEntry().Decision != DecisionRefused {
		t.Errorf("audited as %+v", h.lastEntry())
	}
}

func TestApproveRunsTheProposedCallOnce(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)

	h.deliver(message(alice, aliceDM, "/restart nginx"))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("a write ran before it was approved")
	}
	prop, id := h.proposal()
	for _, want := range []string{"docker_restart", `{"name":"nginx"}`, "write", "1001"} {
		if !strings.Contains(prop.Text, want) {
			t.Errorf("proposal %q does not name %q", prop.Text, want)
		}
	}
	if got := h.lastEntry(); got.Decision != DecisionProposed || got.Approval != id {
		t.Errorf("proposal audited as %+v", got)
	}

	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))

	runs := h.tools.executed()
	if len(runs) != 1 || runs[0].Tool != "docker_restart" || runs[0].Args["name"] != "nginx" {
		t.Fatalf("want docker_restart nginx once, got %+v", runs)
	}
	edits := h.tg.editedMessages()
	if len(edits) != 1 || edits[0].MessageID != prop.MessageID || !strings.Contains(edits[0].Text, "Approved by 1001 and ran") {
		t.Fatalf("the proposal was not edited to show the outcome: %+v", edits)
	}
	if kb := edits[0].Markup; kb == nil || len(kb.InlineKeyboard) != 0 {
		t.Errorf("the buttons were left on an answered proposal: %+v", kb)
	}
	if got := h.lastEntry(); got.Decision != DecisionApproved || !strings.Contains(got.Result, "restarted") {
		t.Errorf("approval audited as %+v", got)
	}

	// The same button again: single use.
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if runs := h.tools.executed(); len(runs) != 1 {
		t.Fatalf("a used approval ran again: %d runs", len(runs))
	}
	answers := h.tg.callbackAnswers()
	if last := answers[len(answers)-1]; !strings.Contains(last["text"].(string), "already approved") {
		t.Errorf("replay answered %v", last)
	}
	if got := h.lastEntry(); got.Decision != DecisionRefused || got.Error != "already approved" {
		t.Errorf("replay audited as %+v", got)
	}
}

func TestDeclineRunsNothing(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()

	h.deliver(press(alice, aliceDM, prop.MessageID, "decline:"+id))
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))

	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("a declined call ran: %+v", runs)
	}
	edits := h.tg.editedMessages()
	if len(edits) != 1 || !strings.Contains(edits[0].Text, "Declined by 1001. Nothing was run.") {
		t.Fatalf("edits: %+v", edits)
	}
	entries := h.entries()
	if entries[1].Decision != DecisionDeclined || entries[2].Decision != DecisionRefused || entries[2].Error != "already declined" {
		t.Errorf("audit: %+v", entries)
	}
}

func TestAnApprovalExpires(t *testing.T) {
	t.Run("pressed after it lapsed", func(t *testing.T) {
		h := newHarness(t, capability.RiskWrite)
		h.deliver(message(alice, aliceDM, "/restart nginx"))
		prop, id := h.proposal()

		h.clock.Advance(5 * time.Minute)
		h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))

		if runs := h.tools.executed(); len(runs) != 0 {
			t.Fatalf("an expired approval ran")
		}
		if e := h.lastEntry(); e.Decision != DecisionExpired || e.UserID != alice || e.Tool != "docker_restart" {
			t.Errorf("audited as %+v", e)
		}
		if edits := h.tg.editedMessages(); len(edits) != 1 || !strings.Contains(edits[0].Text, "Expired") {
			t.Errorf("edits: %+v", edits)
		}
	})

	t.Run("left unanswered", func(t *testing.T) {
		h := newHarness(t, capability.RiskWrite)
		h.deliver(message(alice, aliceDM, "/restart nginx"))
		prop, id := h.proposal()

		h.clock.Advance(4 * time.Minute)
		h.bot.sweep(t.Context())
		if edits := h.tg.editedMessages(); len(edits) != 0 {
			t.Fatalf("expired a minute early: %+v", edits)
		}
		h.clock.Advance(time.Minute)
		h.bot.sweep(t.Context())

		edits := h.tg.editedMessages()
		if len(edits) != 1 || edits[0].MessageID != prop.MessageID || !strings.Contains(edits[0].Text, "Expired") {
			t.Fatalf("the lapsed proposal was not edited: %+v", edits)
		}
		if e := h.lastEntry(); e.Decision != DecisionExpired || e.Approval != id || e.UserID != alice {
			t.Errorf("audited as %+v", e)
		}
		h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
		if runs := h.tools.executed(); len(runs) != 0 {
			t.Fatalf("an expired approval ran")
		}
	})
}

// An approval is the asker's decision. Somebody else on the list who can see
// the button in a group cannot make it for them, and somebody not on the list
// gets no answer at all.
func TestOnlyTheAskerCanAnswer(t *testing.T) {
	h := newHarness(t, capability.RiskWrite, alice, bob)
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()

	h.deliver(press(stranger, aliceDM, prop.MessageID, "approve:"+id))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("someone not on the list approved a call")
	}
	if answers := h.tg.callbackAnswers(); len(answers) != 0 {
		t.Errorf("someone not on the list was answered: %v", answers)
	}
	if e := h.lastEntry(); e.UserID != stranger || e.Decision != DecisionRefused || !strings.Contains(e.Error, "allowed_users") {
		t.Errorf("audited as %+v", e)
	}

	h.deliver(press(bob, aliceDM, prop.MessageID, "approve:"+id))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("another allowed user approved someone else's call")
	}
	if e := h.lastEntry(); e.UserID != bob || e.Decision != DecisionRefused || !strings.Contains(e.Error, "belongs to user 1001") {
		t.Errorf("audited as %+v", e)
	}

	// Still waiting for the person who asked.
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if runs := h.tools.executed(); len(runs) != 1 {
		t.Fatalf("the asker could not approve after the refusals: %d runs", len(runs))
	}
}

// The button carries only an ID. Pressing it from another chat, or a copy of
// its data on another message, does not reach the call.
func TestAnApprovalIsBoundToItsChatAndMessage(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()

	h.deliver(press(alice, bobDM, prop.MessageID, "approve:"+id))
	h.deliver(press(alice, aliceDM, prop.MessageID+1, "approve:"+id))
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:0000000000000000"))

	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("ran from the wrong chat, message or id: %+v", runs)
	}
	for _, e := range h.entries()[1:] {
		if e.Decision != DecisionRefused {
			t.Errorf("audited as %+v", e)
		}
	}
}

func TestDestructiveNeedsTwoConfirmations(t *testing.T) {
	h := newHarness(t, capability.RiskDestructive)
	h.deliver(message(alice, aliceDM, "/stop nginx"))
	prop, id := h.proposal()
	if !strings.Contains(prop.Text, "Risk: destructive") {
		t.Errorf("proposal does not say destructive: %q", prop.Text)
	}

	// Confirm before Approve is not a shortcut.
	h.deliver(press(alice, aliceDM, prop.MessageID, "confirm:"+id))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("confirm before approve ran it")
	}

	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("one approval ran a destructive call")
	}
	edits := h.tg.editedMessages()
	if len(edits) != 1 || !strings.Contains(edits[0].Text, "press Confirm") {
		t.Fatalf("no second confirmation was asked for: %+v", edits)
	}
	second := edits[0].Markup.InlineKeyboard[0]
	if second[0].Text != "Decline" || !strings.HasPrefix(second[1].CallbackData, "confirm:") {
		t.Errorf("the second keyboard should put Decline where Approve was: %+v", second)
	}

	// A double tap on Approve is not the second confirmation.
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatal("approving twice ran a destructive call")
	}

	h.deliver(press(alice, aliceDM, prop.MessageID, "confirm:"+id))
	runs := h.tools.executed()
	if len(runs) != 1 || runs[0].Tool != "docker_stop" {
		t.Fatalf("want docker_stop once after confirm, got %+v", runs)
	}

	var decisions []Decision
	for _, e := range h.entries() {
		decisions = append(decisions, e.Decision)
	}
	// Approved three times: the first press, then before and after it ran.
	want := []Decision{DecisionProposed, DecisionRefused, DecisionApproved, DecisionRefused, DecisionApproved, DecisionApproved}
	if len(decisions) != len(want) {
		t.Fatalf("audit decisions %v, want %v", decisions, want)
	}
	for i := range want {
		if decisions[i] != want[i] {
			t.Fatalf("audit decisions %v, want %v", decisions, want)
		}
	}
}

func TestOffsetAdvancesSoUpdatesAreNotHandledTwice(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	first := h.push(message(alice, aliceDM, "/help"))
	second := h.push(message(alice, aliceDM, "/help"))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.bot.Run(ctx) }()
	waitFor(t, func() bool { return len(h.tg.sentMessages()) == 2 })
	// The poll after the batch has to ask past it.
	waitFor(t, func() bool {
		h.tg.mu.Lock()
		defer h.tg.mu.Unlock()
		return len(h.tg.offsets) >= 2 && h.tg.offsets[len(h.tg.offsets)-1] == second+1
	})
	cancel()
	<-done

	h.tg.mu.Lock()
	offsets := append([]int64(nil), h.tg.offsets...)
	h.tg.mu.Unlock()
	if offsets[0] != 0 {
		t.Errorf("first poll asked from %d", offsets[0])
	}
	if first+1 != second {
		t.Fatalf("fake handed out ids %d, %d", first, second)
	}
	if n := len(h.tg.sentMessages()); n != 2 {
		t.Errorf("answered %d times for 2 updates", n)
	}
}

// A server that serves an update again — after a restart before it was
// confirmed, or one that has lost track — does not get it handled again.
func TestAnUpdateServedTwiceIsHandledOnce(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.tg.replay = true
	h.push(message(alice, aliceDM, "/status"))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.bot.Run(ctx) }()
	waitFor(t, func() bool {
		h.tg.mu.Lock()
		defer h.tg.mu.Unlock()
		return len(h.tg.offsets) >= 4
	})
	cancel()
	<-done

	if n := len(h.tools.executed()); n != 1 {
		t.Fatalf("one update ran %d times", n)
	}
}

func TestRunStopsCleanlyAndConfirmsWhatItHandled(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	id := h.push(message(alice, aliceDM, "/help"))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.bot.Run(ctx) }()
	waitFor(t, func() bool { return len(h.tg.sentMessages()) == 1 })
	// Cancel while the next long poll is held open.
	waitFor(t, func() bool {
		h.tg.mu.Lock()
		defer h.tg.mu.Unlock()
		return len(h.tg.offsets) >= 2
	})
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v on cancel", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("stopping took %s; the long poll was not interrupted", waited)
	}
	if strings.Contains(h.log.String(), "trying again") {
		t.Errorf("a cancelled poll was reported as a failure: %s", h.log.String())
	}
	_ = id
}

// Stopping between a handled batch and the next poll leaves the batch
// unconfirmed; the next process would get it again. Run confirms it on the
// way out.
func TestConfirmOnStopTellsTelegramWhatWasHandled(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.bot.offset, h.bot.confirmed = 205, 200
	h.bot.confirm()
	h.tg.mu.Lock()
	defer h.tg.mu.Unlock()
	if len(h.tg.offsets) != 1 || h.tg.offsets[0] != 205 || h.tg.timeouts[0] != 0 {
		t.Fatalf("want one getUpdates offset=205 timeout=0, got offsets %v timeouts %v", h.tg.offsets, h.tg.timeouts)
	}
}

func TestAFailingPollBacksOffAndRecovers(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.tg.failNext, h.tg.failStatus = 3, http.StatusBadGateway
	h.push(message(alice, aliceDM, "/help"))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.bot.Run(ctx) }()
	waitFor(t, func() bool { return len(h.tg.sentMessages()) == 1 })
	cancel()
	<-done

	if n := strings.Count(h.log.String(), "trying again"); n != 3 {
		t.Errorf("want 3 failures logged, got %d:\n%s", n, h.log.String())
	}
	for _, d := range []string{"10ms", "20ms", "40ms"} {
		if !strings.Contains(h.log.String(), "trying again in "+d) {
			t.Errorf("backoff did not reach %s:\n%s", d, h.log.String())
		}
	}
}

func TestAuditLogIsAppendOnlyJSONLinesOnlyTheOwnerCanRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	h := newHarness(t, capability.RiskWrite)

	h.deliver(message(alice, aliceDM, "/status"))
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	prop, id := h.proposal()
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))

	info, err := os.Stat(h.audit)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("audit log is %04o, want 0600", perm)
	}

	entries := h.entries()
	if len(entries) != 4 {
		t.Fatalf("want 4 entries, got %+v", entries)
	}
	status, proposed, running, approved := entries[0], entries[1], entries[2], entries[3]
	if running.Decision != DecisionApproved || running.Result != "running" {
		t.Errorf("no entry was written before the call ran: %+v", running)
	}
	if status.Command != "/status" || status.Tool != "system_status" || status.Risk != "read" || status.Decision != DecisionAllowed || status.Result == "" {
		t.Errorf("status entry: %+v", status)
	}
	var args map[string]any
	if err := json.Unmarshal(approved.Args, &args); err != nil || args["name"] != "nginx" {
		t.Errorf("approved entry args: %s", approved.Args)
	}
	if proposed.Approval != id || approved.Approval != id || approved.UserID != alice || approved.Risk != "write" {
		t.Errorf("proposal and approval are not tied together: %+v / %+v", proposed, approved)
	}
	for _, e := range entries {
		if _, err := time.Parse(time.RFC3339Nano, e.Time); err != nil {
			t.Errorf("entry time %q: %v", e.Time, err)
		}
	}
}

// The token is in every request path, which is where the watcher's log would
// print it from if an error carried the URL — and that log is journald or a
// launchd file that people paste into issues. None of what the chat writes
// may carry it: its log, its audit file, or the errors themselves.
func TestTheTokenNeverReachesTheLogOrTheAuditFile(t *testing.T) {
	t.Run("telegram refuses the token", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		h.tg.failNext, h.tg.failStatus = 2, http.StatusUnauthorized
		h.push(message(alice, aliceDM, "/status"))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- h.bot.Run(ctx) }()
		waitFor(t, func() bool { return len(h.tg.sentMessages()) == 1 })
		cancel()
		<-done

		assertNoToken(t, h.log.String())
		if !strings.Contains(h.log.String(), "does not recognise notify.telegram.bot_token") {
			t.Errorf("a refused token should be named as the cause:\n%s", h.log.String())
		}
		raw, _ := os.ReadFile(h.audit)
		assertNoToken(t, string(raw))
	})

	t.Run("nothing is listening", func(t *testing.T) {
		h := newHarness(t, capability.RiskRead)
		h.tg.srv.Close()

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- h.bot.Run(ctx) }()
		waitFor(t, func() bool { return strings.Count(h.log.String(), "trying again") >= 2 })
		cancel()
		<-done

		assertNoToken(t, h.log.String())
		if !strings.Contains(h.log.String(), "connection refused") {
			t.Errorf("the cause was lost along with the token:\n%s", h.log.String())
		}
	})

	t.Run("an error that quotes the path anyway", func(t *testing.T) {
		c := newClient("http://127.0.0.1:1", testToken, time.Second)
		err := c.redact(&apiError{Method: "getUpdates", Code: 400, Description: "bad path /bot" + testToken + "/getUpdates"})
		assertNoToken(t, err.Error())
		if !strings.Contains(err.Error(), "[bot token]") {
			t.Errorf("redact did not say what it removed: %v", err)
		}
	})
}

func assertNoToken(t *testing.T, s string) {
	t.Helper()
	if strings.Contains(s, testToken) || strings.Contains(s, "AAH-not-a-real-token") {
		t.Fatalf("the bot token reached the output:\n%s", s)
	}
}

func TestNewRefusesWithoutAllowedUsers(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	_, err := New(Options{Token: testToken, Tools: h.tools, AuditPath: h.audit})
	if err == nil || !strings.Contains(err.Error(), "allowed_users") {
		t.Fatalf("want a refusal naming allowed_users, got %v", err)
	}
}

// /cmd@name is ours only when name is this bot's, from getMe. Until getMe
// has answered, no @name is.
func TestCommandsAddressedToABot(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.deliver(message(alice, aliceDM, "/status@HomeButler_Bot"))
	h.deliver(message(alice, aliceDM, "/status@other_bot"))
	runs := h.tools.executed()
	if len(runs) != 1 || runs[0].Tool != "system_status" {
		t.Fatalf("want only /status@homebutler_bot to run, got %+v", runs)
	}
	if n := len(h.tg.sentMessages()); n != 1 {
		t.Errorf("a command for another bot was answered: %d answers", n)
	}
	if e := h.lastEntry(); e.Decision != DecisionIgnored || e.Error != "addressed to another bot" {
		t.Errorf("audited as %+v", e)
	}

	h.bot.username, h.bot.identified = "", false
	h.deliver(message(alice, aliceDM, "/status@homebutler_bot"))
	if n := len(h.tools.executed()); n != 1 {
		t.Errorf("with no username known, /status@anything ran")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting")
}
