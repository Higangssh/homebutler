package chat

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/watch"
)

// A docker that hangs does not hold the plain line past the chat's stop:
// the alert waiting on it is handed back as soon as the chat stops, well
// inside the time watch start gives it.
func TestHungContextIsHandedBackPromptlyOnStop(t *testing.T) {
	h := newHarnessWith(t, capability.RiskWrite, func(o *Options) { o.AlertContextWithin = 4 * time.Second })
	h.tools.delay = 5 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.bot.Run(ctx) }()
	waitFor(t, func() bool { return h.longPolls() > 0 })

	var fb fallbackCounter
	if !h.bot.Alert(demoIncident(), alertRestart, alice, fb.fn()) {
		t.Fatal("not taken")
	}
	waitFor(t, func() bool { return h.ran("incident_context") == 1 })
	stopped := time.Now()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if took := time.Since(stopped); took > 2*time.Second || fb.n.Load() != 1 {
		t.Fatalf("handed back %d after %s", fb.n.Load(), took)
	}
}

// Alerts about one target arrive in the order they were taken; another
// target does not wait behind them.
func TestAlertsForOneTargetKeepTheirOrder(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tools.delay = 800 * time.Millisecond
	stop := h.running()
	defer stop()

	down := demoIncident()
	up := down
	up.Recovered = true
	other := watch.Incident{ID: "pve-1", Container: "pve", Source: "proxmox", Recovered: true, DetectedAt: down.DetectedAt}
	h.bot.Alert(down, alertRestart, 0, nil)
	h.bot.Alert(up, alertRecovered, 0, nil)
	h.bot.Alert(other, alertRecovered, 0, nil)

	waitFor(t, func() bool { return len(h.alertMessages()) == 3 })
	var order []string
	for _, m := range h.alertMessages() {
		order = append(order, firstLine(m.Text))
	}
	if !strings.HasPrefix(order[0], "🟢 pve recovered") {
		t.Errorf("the other target waited behind the slow one: %q", order)
	}
	if !strings.Contains(order[1], "nextcloud crashed") || !strings.Contains(order[2], "nextcloud recovered") {
		t.Errorf("one target's alerts out of order: %q", order)
	}
}

// A fallback that panics is contained: the chat keeps running, and stops
// cleanly.
func TestAFallbackThatPanicsIsContained(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tg.failSends, h.tg.sendStatus = 100, http.StatusInternalServerError
	stop := h.running()
	if !h.bot.Alert(demoIncident(), alertRestart, alice, func(int64) func(bool) { return func(bool) { panic("the plain line fell over") } }) {
		t.Fatal("not taken")
	}
	waitFor(t, func() bool { return strings.Contains(h.log.String(), "panic while handing an alert back") })
	stop()

	// And on the way out, for one that was still waiting.
	h.bot.finishAll([]*alertJob{{covered: alice, owed: map[int64]func(bool){alice: func(bool) { panic("again") }}}})
}

// Calls given up on are counted while they run; past maxAbandoned no new
// one is started.
func TestAbandonedContextCallsAreCapped(t *testing.T) {
	h := newHarnessWith(t, capability.RiskWrite, func(o *Options) { o.AlertContextWithin = 20 * time.Millisecond })
	h.tools.delay = 3 * time.Second
	for range maxAbandoned + 3 {
		_, _ = h.bot.alertContext(t.Context(), demoIncident())
	}
	if n := h.ran("incident_context"); n != maxAbandoned {
		t.Fatalf("%d calls started while %d hung; want %d", n, maxAbandoned, maxAbandoned)
	}
	_, err := h.bot.alertContext(t.Context(), demoIncident())
	if err == nil || !strings.Contains(err.Error(), "was not started: 8 earlier calls have not answered yet") {
		t.Fatalf("err %v", err)
	}
}

// The clock jumps a day ahead and back: each slot is still sent once.
func TestDigestClockJumpsDoNotSendASlotTwice(t *testing.T) {
	h := digestHarness(t, 8, 30)
	d := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	set := func(at time.Time) {
		h.clock.mu.Lock()
		h.clock.now = at
		h.clock.mu.Unlock()
	}
	for _, at := range []time.Time{d, d.Add(24 * time.Hour), d.Add(5 * time.Minute), d.Add(24 * time.Hour)} {
		set(at)
		h.bot.digestTick(t.Context())
	}
	if n := len(h.digests()); n != 2 {
		t.Fatalf("%d digests for two slots", n)
	}
}
