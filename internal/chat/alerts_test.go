package chat

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
)

// demoIncident is the demo server's incident with changes around it.
func demoIncident() watch.Incident {
	exit := 137
	return watch.Incident{
		ID: "demo-nextcloud-20260430T120000Z", Container: "nextcloud", Kind: watch.KindDocker,
		DetectedAt: time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC), ExitCode: &exit,
		CrashAnalysis: &watch.CrashSummary{Category: "oom", Reason: "killed for running out of memory", Confidence: "high"},
	}
}

// alertMessages are the messages sent with alert buttons, in order.
func (h *harness) alertMessages() []sentMessage {
	var out []sentMessage
	for _, m := range h.tg.sentMessages() {
		if m.Markup == nil || len(m.Markup.InlineKeyboard) == 0 {
			continue
		}
		last := m.Markup.InlineKeyboard[0][len(m.Markup.InlineKeyboard[0])-1]
		if strings.HasPrefix(last.CallbackData, actionAlertDismiss+":") {
			out = append(out, m)
		}
	}
	return out
}

func buttonTexts(m sentMessage) []string {
	var out []string
	for _, b := range m.Markup.InlineKeyboard[0] {
		out = append(out, b.Text)
	}
	return out
}

// button is the callback data of the button with this text.
func button(t *testing.T, m sentMessage, text string) string {
	t.Helper()
	for _, b := range m.Markup.InlineKeyboard[0] {
		if b.Text == text {
			return b.CallbackData
		}
	}
	t.Fatalf("no %s button on %q", text, m.Text)
	return ""
}

func (h *harness) ran(tool string) int {
	n := 0
	for _, c := range h.tools.executed() {
		if c.Tool == tool {
			n++
		}
	}
	return n
}

func (h *harness) sendAlert(inc watch.Incident, status string) {
	h.t.Helper()
	h.bot.sendAlert(h.t.Context(), &alertJob{inc: inc, status: status})
}

func TestAlertCarriesWhatChangedAndTheNote(t *testing.T) {
	h := newHarness(t, capability.RiskWrite, alice, bob)
	h.sendAlert(demoIncident(), alertRestart)

	alerts := h.alertMessages()
	if len(alerts) != 2 {
		t.Fatalf("%d alerts sent; want one to each allowed user", len(alerts))
	}
	if alerts[0].ChatID != aliceDM || alerts[1].ChatID != bobDM {
		t.Fatalf("alerts went to %d and %d", alerts[0].ChatID, alerts[1].ChatID)
	}
	if button(t, alerts[0], "Restart") == button(t, alerts[1], "Restart") {
		t.Error("two people's alerts share one button")
	}
	text := alerts[0].Text
	for _, want := range []string{
		"nextcloud (docker) restarted, 2026-04-30 12:00 UTC",
		"Crash: killed for running out of memory (oom, high confidence)",
		"image: nextcloud — nextcloud:28 → nextcloud:29",
		"new: redis-cache — now running",
		"Note: These are the changes between the report at 2026-04-30T06:00:00Z",
		"Any of them may have happened after the incident rather than before it.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the alert does not say %q:\n%s", want, text)
		}
	}
	if got := buttonTexts(alerts[0]); !slices.Equal(got, []string{"Restart", "Logs", "Dismiss"}) {
		t.Errorf("buttons %v", got)
	}
	// incident_context once, for both people, and nothing else.
	if runs := h.tools.executed(); len(runs) != 1 || runs[0].Tool != "incident_context" || runs[0].Args["id"] != "demo-nextcloud-20260430T120000Z" {
		t.Errorf("ran %+v; want incident_context for the incident", runs)
	}
}

func TestAlertAboveTheCeilingOffersNoRestart(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.sendAlert(demoIncident(), alertRestart)
	alerts := h.alertMessages()
	if len(alerts) != 1 {
		t.Fatalf("%d alerts", len(alerts))
	}
	if got := buttonTexts(alerts[0]); !slices.Equal(got, []string{"Logs", "Dismiss"}) {
		t.Errorf("buttons %v at max_risk read", got)
	}
	if !strings.Contains(alerts[0].Text, "Restart is not offered: docker_restart is classed write, and chat.max_risk is read.") {
		t.Errorf("the alert does not say why there is no Restart:\n%s", alerts[0].Text)
	}
}

func TestRecoveryAndFlappingAlertsOfferNoRestart(t *testing.T) {
	h := newHarness(t, capability.RiskDestructive)

	flapping := demoIncident()
	flapping.Flapping = &watch.FlappingResult{IsFlapping: true, Level: "warning", Count: 4, Window: "short"}
	h.sendAlert(flapping, alertFlapping)
	pve := watch.Incident{ID: "pve-1", Container: "pve", Source: "proxmox", Recovered: true,
		PostLogs: "pve answers again", DetectedAt: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	h.sendAlert(pve, alertRecovered)

	alerts := h.alertMessages()
	if len(alerts) != 2 {
		t.Fatalf("%d alerts", len(alerts))
	}
	if got := buttonTexts(alerts[0]); !slices.Equal(got, []string{"Logs", "Dismiss"}) {
		t.Errorf("flapping: buttons %v", got)
	}
	if !strings.Contains(alerts[0].Text, "nextcloud (docker) is flapping") || !strings.Contains(alerts[0].Text, "Flapping: warning, 4 restarts in the short window") {
		t.Errorf("flapping alert:\n%s", alerts[0].Text)
	}
	if got := buttonTexts(alerts[1]); !slices.Equal(got, []string{"Dismiss"}) {
		t.Errorf("recovery: buttons %v", got)
	}
	if !strings.Contains(alerts[1].Text, "pve (proxmox) recovered") {
		t.Errorf("recovery alert:\n%s", alerts[1].Text)
	}
	// A recovery reads nothing: there is nothing to explain.
	if h.ran("incident_context") != 1 {
		t.Errorf("incident_context ran %d times; want once, for the flapping alert", h.ran("incident_context"))
	}
}

// Restart on an alert opens a proposal and runs nothing; only Approve on the
// proposal, from the person who tapped, runs it, and only once.
func TestAlertRestartOpensAFreshProposal(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.sendAlert(demoIncident(), alertRestart)
	a := h.alertMessages()[0]

	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Restart")))
	if h.ran("docker_restart") != 0 {
		t.Fatal("the Restart button ran the restart")
	}
	p, id := h.proposal()
	if !strings.Contains(p.Text, "Proposed: docker_restart") || !strings.Contains(p.Text, `name = "nextcloud"`) ||
		!strings.Contains(p.Text, "the Restart button on the alert for nextcloud") {
		t.Fatalf("proposal:\n%s", p.Text)
	}
	if e := h.lastEntry(); e.Decision != DecisionProposed || e.Tool != "docker_restart" {
		t.Errorf("audit: %+v", e)
	}

	// A second tap while it waits does not open another.
	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Restart")))
	if h.proposals() != 2 { // the alert and one proposal
		t.Fatalf("%d messages with buttons; a second tap opened another proposal", h.proposals())
	}

	h.deliver(press(alice, aliceDM, p.MessageID, callbackData(actionApprove, id)))
	if h.ran("docker_restart") != 1 {
		t.Fatalf("docker_restart ran %d times after Approve", h.ran("docker_restart"))
	}
	// A replayed Approve finds it answered.
	h.deliver(press(alice, aliceDM, p.MessageID, callbackData(actionApprove, id)))
	if h.ran("docker_restart") != 1 {
		t.Fatal("a replayed Approve ran it again")
	}
}

// An alert read an hour later: its Restart opens a proposal with its own
// five minutes, and one left to expire does not run, however it is tapped.
func TestAlertReadLateProposesAgainAndExpiryHolds(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.sendAlert(demoIncident(), alertRestart)
	a := h.alertMessages()[0]

	h.clock.Advance(time.Hour)
	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Restart")))
	p, id := h.proposal()
	h.clock.Advance(6 * time.Minute)
	h.deliver(press(alice, aliceDM, p.MessageID, callbackData(actionApprove, id)))
	if h.ran("docker_restart") != 0 {
		t.Fatal("an expired proposal from an alert ran")
	}

	// The expired one no longer blocks a new proposal from the alert.
	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Restart")))
	p2, id2 := h.proposal()
	if id2 == id {
		t.Fatal("the expired proposal was offered again")
	}
	h.deliver(press(alice, aliceDM, p2.MessageID, callbackData(actionApprove, id2)))
	if h.ran("docker_restart") != 1 {
		t.Fatalf("docker_restart ran %d times", h.ran("docker_restart"))
	}

	// Past a day the alert's buttons answer, and do nothing.
	before := h.proposals()
	h.clock.Advance(25 * time.Hour)
	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Restart")))
	if h.proposals() != before {
		t.Fatal("a day-old alert opened a proposal")
	}
	if e := h.lastEntry(); e.Decision != DecisionRefused || e.Error != "alert too old" {
		t.Errorf("audit: %+v", e)
	}
}

// Nobody but the person an alert was sent to, in their private chat, on
// that message, gets anything from its buttons.
func TestAlertButtonsRefuseEveryoneElse(t *testing.T) {
	h := newHarness(t, capability.RiskDestructive, alice, bob)
	h.sendAlert(demoIncident(), alertRestart)
	alerts := h.alertMessages()
	a := alerts[0] // alice's
	restart := button(t, a, "Restart")
	logs := button(t, a, "Logs")

	cases := []struct {
		name string
		u    tgUpdate
	}{
		{"a stranger", press(stranger, stranger, a.MessageID, restart)},
		{"a group", press(alice, group, a.MessageID, restart)},
		{"another allowed user", press(bob, bobDM, a.MessageID, restart)},
		{"another allowed user's logs", press(bob, bobDM, a.MessageID, logs)},
		{"the right person on another message", press(alice, aliceDM, a.MessageID+100, restart)},
		{"an alert from before a restart", press(alice, aliceDM, a.MessageID, actionAlertRestart+":0123456789abcdef")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := h.proposals()
			h.deliver(tc.u)
			if h.proposals() != before {
				t.Error("a proposal was opened")
			}
			if n := len(h.tools.executed()); n != 1 { // incident_context only
				t.Errorf("%d tool runs", n)
			}
		})
	}
	// The stranger and the group were not answered at all.
	for _, ans := range h.tg.callbackAnswers() {
		if text, _ := ans["text"].(string); strings.Contains(text, "Proposed") {
			t.Errorf("answered %v", ans)
		}
	}
}

// A Restart button forged onto an alert that did not offer one, at a
// ceiling that does not allow it, proposes nothing.
func TestAlertRestartRespectsTheCeiling(t *testing.T) {
	h := newHarness(t, capability.RiskRead)
	h.sendAlert(demoIncident(), alertRestart)
	a := h.alertMessages()[0]
	_, id, _ := strings.Cut(button(t, a, "Dismiss"), ":")
	h.deliver(press(alice, aliceDM, a.MessageID, callbackData(actionAlertRestart, id)))
	if h.proposals() != 1 || h.ran("docker_restart") != 0 {
		t.Fatalf("proposals %d, restarts %d", h.proposals(), h.ran("docker_restart"))
	}
	if e := h.lastEntry(); e.Decision != DecisionRefused {
		t.Errorf("audit: %+v", e)
	}

	// Within the ceiling, a flapping alert offers no Restart either, and
	// one forged onto it proposes nothing.
	h2 := newHarness(t, capability.RiskWrite)
	flapping := demoIncident()
	flapping.Flapping = &watch.FlappingResult{IsFlapping: true, Level: "warning", Count: 4, Window: "short"}
	h2.sendAlert(flapping, alertFlapping)
	f := h2.alertMessages()[0]
	_, fid, _ := strings.Cut(button(t, f, "Dismiss"), ":")
	h2.deliver(press(alice, aliceDM, f.MessageID, callbackData(actionAlertRestart, fid)))
	if h2.proposals() != 1 || h2.ran("docker_restart") != 0 {
		t.Fatalf("flapping: proposals %d, restarts %d", h2.proposals(), h2.ran("docker_restart"))
	}
}

func TestAlertLogsAndDismiss(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.sendAlert(demoIncident(), alertRestart)
	a := h.alertMessages()[0]

	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Logs")))
	if h.ran("docker_logs") != 1 {
		t.Fatalf("docker_logs ran %d times", h.ran("docker_logs"))
	}
	if !strings.Contains(h.lastText(), "nextcloud") {
		t.Errorf("logs answer:\n%s", h.lastText())
	}
	for _, c := range h.tools.executed() {
		if c.Tool == "docker_logs" && c.Args["name"] != "nextcloud" {
			t.Errorf("logs for %v", c.Args)
		}
	}

	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Dismiss")))
	edits := h.tg.editedMessages()
	if len(edits) == 0 || !strings.HasSuffix(edits[len(edits)-1].Text, "Dismissed.") || len(edits[len(edits)-1].Markup.InlineKeyboard) != 0 {
		t.Fatalf("dismiss did not take the buttons off: %+v", edits)
	}
	// Dismissed, its buttons do nothing.
	h.deliver(press(alice, aliceDM, a.MessageID, button(t, a, "Restart")))
	if h.proposals() != 1 {
		t.Error("a dismissed alert opened a proposal")
	}
}

// A hosted model words the alert from incident_context with every log field
// withheld, offered no tools, and the note is still shown as it came.
func TestAlertWordedByAHostedModelGetsNoLogs(t *testing.T) {
	bothShapes(t, func(t *testing.T, kind string) {
		h, fm := modelHarness(t, kind, capability.RiskWrite, false, say("nextcloud went down after its image moved to 29."))
		ctx, err := h.tools.Server.Execute(mustPrepare(t, h, "incident_context", map[string]any{"id": "demo-nextcloud-20260430T120000Z"}))
		if err != nil {
			t.Fatal(err)
		}
		// The same answer with logs in it, as a tool that grew them would give.
		withLogs := map[string]any{}
		if err := decode(ctx, &withLogs); err != nil {
			t.Fatal(err)
		}
		inc := withLogs["incident"].(map[string]any)
		inc["pre_logs"] = "SECRET_LOG_LINE password=hunter2"
		inc["post_logs"] = "SECRET_LOG_LINE again"
		h.tools.answers = map[string]any{"incident_context": withLogs}

		h.sendAlert(demoIncident(), alertRestart)
		if fm.requestCount() != 1 {
			t.Fatalf("the model was asked %d times", fm.requestCount())
		}
		raw := fm.raw(0)
		if strings.Contains(raw, "SECRET_LOG_LINE") || strings.Contains(raw, "hunter2") {
			t.Fatal("a hosted model was sent container logs in an alert")
		}
		if !strings.Contains(raw, withheld) {
			t.Error("the log fields were not marked withheld")
		}
		if _, offered := fm.request(0)["tools"]; offered {
			t.Error("wording an alert offered the model tools")
		}
		text := h.alertMessages()[0].Text
		if !strings.Contains(text, "nextcloud went down after its image moved to 29.") ||
			!strings.Contains(text, "Any of them may have happened after the incident rather than before it.") {
			t.Errorf("alert:\n%s", text)
		}
		if strings.Contains(text, "image: nextcloud — nextcloud:28") {
			t.Error("the structured list was sent beside the model's words")
		}
	})
}

// A model that fails leaves the structured alert, saying so.
func TestAlertFallsBackWhenTheModelFails(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false,
		step{status: 529, errBody: `{"type":"error","error":{"type":"overloaded_error","message":"x"}}`})
	h.sendAlert(demoIncident(), alertRestart)
	text := h.alertMessages()[0].Text
	if !strings.Contains(text, "image: nextcloud — nextcloud:28 → nextcloud:29") || !strings.Contains(text, "The model did not word this") {
		t.Errorf("alert:\n%s", text)
	}
}

// Alert is taken only while the chat runs, and what it takes is sent once.
func TestAlertIsTakenOnlyWhileRunning(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	if h.bot.Alert(demoIncident(), alertRestart, 0, nil) {
		t.Fatal("a chat that is not running took an alert")
	}
	stop := h.running()
	if !h.bot.Alert(demoIncident(), alertRestart, 0, nil) {
		t.Fatal("a running chat did not take an alert")
	}
	waitFor(t, func() bool { return len(h.alertMessages()) == 1 })
	stop()
	if h.bot.Alert(demoIncident(), alertRestart, 0, nil) {
		t.Fatal("a stopped chat took an alert")
	}
}

// The watcher's notifier with the chat: one incident reaches the phone once,
// as the chat's message, and the plain Telegram line is not sent beside it.
func TestOneIncidentReachesThePhoneOnce(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	var plain []notify.Event
	d := notify.NewDispatcher(&notify.ProviderConfig{
		Telegram: &notify.TelegramConfig{BotToken: testToken, ChatID: "1001"},
	}, 5*time.Minute)
	d.SetSendFunc(func(cfg *notify.ProviderConfig, ev notify.Event) []error {
		plain = append(plain, ev)
		return nil
	})
	wn := &watch.WatchNotifier{
		Settings:   watch.NotifySettings{Enabled: true, OnIncident: true, OnFlapping: true, Cooldown: "5m"},
		Dispatcher: d, Chat: h.bot, CoveredChat: 1001,
	}
	stop := h.running()
	defer stop()
	now := time.Now()
	inc := demoIncident()
	for range 3 {
		if err := wn.NotifyIncident(inc, watch.FlappingResult{}, inc.CrashAnalysis, now); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return len(h.alertMessages()) == 1 })
	time.Sleep(100 * time.Millisecond)
	if n := len(h.alertMessages()); n != 1 {
		t.Fatalf("%d chat alerts for one incident", n)
	}
	if len(plain) != 0 {
		t.Fatalf("the plain line was sent too: %+v", plain)
	}
}

func mustPrepare(t *testing.T, h *harness, tool string, args map[string]any) mcp.Call {
	t.Helper()
	c, err := h.tools.Prepare(tool, args)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
