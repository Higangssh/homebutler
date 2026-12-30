package chat

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/watch"
)

// fallbackCounter counts the plain lines an alert was handed back for.
type fallbackCounter struct{ n atomic.Int32 }

func (f *fallbackCounter) fn() func(int64) func(bool) {
	return func(int64) func(bool) {
		return func(reached bool) {
			if !reached {
				f.n.Add(1)
			}
		}
	}
}

func incidentNamed(i int) watch.Incident {
	inc := demoIncident()
	inc.Container = fmt.Sprintf("app%d", i)
	inc.ID = ""
	return inc
}

// A docker that does not answer does not hold the alert: it goes out
// without the changes, and says why.
func TestAlertDoesNotWaitForeverOnItsContext(t *testing.T) {
	h := newHarnessWith(t, capability.RiskWrite, func(o *Options) { o.AlertContextWithin = 100 * time.Millisecond })
	h.tools.delay = 3 * time.Second
	began := time.Now()
	h.sendAlert(demoIncident(), alertRestart)
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("the alert waited %s for incident_context", took)
	}
	text := h.alertMessages()[0].Text
	if !strings.Contains(text, "incident_context did not answer within 100ms") {
		t.Errorf("alert:\n%s", text)
	}
}

// One slow alert does not hold the rest: they are put together side by side.
func TestSlowAlertsDoNotQueueBehindEachOther(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tools.delay = 600 * time.Millisecond
	stop := h.running()
	defer stop()
	const n = 8 // 4.8 seconds one after another
	began := time.Now()
	for i := range n {
		if !h.bot.Alert(incidentNamed(i), alertRestart, 0, nil) {
			t.Fatal("not taken")
		}
	}
	waitFor(t, func() bool { return len(h.alertMessages()) == n })
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("%d alerts took %s; they were sent one after another", n, took)
	}
}

// A hosted model that does not answer holds an alert for its own short
// limit, not the chat's two minutes; the list goes out instead.
func TestAlertDoesNotWaitLongForTheModel(t *testing.T) {
	fm := newFakeModel(t, ProviderAnthropic, step{text: "late", delay: 5 * time.Second})
	h := newHarnessWith(t, capability.RiskWrite, func(o *Options) {
		o.Model = &ModelOptions{Provider: ProviderAnthropic, Model: "test-model", APIKey: testAPIKey, BaseURL: fm.srv.URL}
		o.AlertWordWithin = 200 * time.Millisecond
	})
	began := time.Now()
	h.sendAlert(demoIncident(), alertRestart)
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("the alert waited %s for the model", took)
	}
	text := h.alertMessages()[0].Text
	if !strings.Contains(text, "image: nextcloud — nextcloud:28 → nextcloud:29") ||
		!strings.Contains(text, "The model did not word this: it took longer than 200ms") {
		t.Errorf("alert:\n%s", text)
	}
}

// Telegram asks to wait: the alert waits once, is sent, and is not handed
// back.
func TestAlertWaitsOutRetryAfterOnce(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tg.failSends, h.tg.sendStatus, h.tg.sendRetryAfter = 1, http.StatusTooManyRequests, 1
	var fb fallbackCounter
	j := h.bot.newJob(demoIncident(), alertRestart, alice, fb.fn())
	h.bot.sendAlert(t.Context(), j)
	h.bot.finish(j)
	if len(h.alertMessages()) != 1 || fb.n.Load() != 0 {
		t.Fatalf("alerts %d, handed back %d; want sent after the wait", len(h.alertMessages()), fb.n.Load())
	}
}

// Telegram refuses the alert: the covered chat gets the plain line instead,
// once.
func TestAlertTelegramRefusedGoesOutPlain(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tg.failSends, h.tg.sendStatus = 2, http.StatusInternalServerError
	var fb fallbackCounter
	j := h.bot.newJob(demoIncident(), alertRestart, alice, fb.fn())
	h.bot.sendAlert(t.Context(), j)
	h.bot.finish(j)
	if len(h.alertMessages()) != 0 || fb.n.Load() != 1 {
		t.Fatalf("alerts %d, handed back %d; want the plain line once", len(h.alertMessages()), fb.n.Load())
	}
}

// Putting the alert together panics: the plain line goes out.
func TestAlertThatPanicsGoesOutPlain(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tools.panicPrepare = "incident_context"
	stop := h.running()
	defer stop()
	var fb fallbackCounter
	if !h.bot.Alert(demoIncident(), alertRestart, alice, fb.fn()) {
		t.Fatal("not taken")
	}
	waitFor(t, func() bool { return fb.n.Load() == 1 })
	if !strings.Contains(h.log.String(), "panic while sending an alert") {
		t.Errorf("log: %s", h.log.String())
	}
}

// The chat stops with alerts in flight and waiting: every one of them is
// handed back before Run returns, and none is lost.
func TestAlertsWaitingWhenTheChatStopsGoOutPlain(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.tools.delay = 500 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.bot.Run(ctx) }()
	waitFor(t, func() bool { return h.longPolls() > 0 })

	var fb fallbackCounter
	const n = alertWorkers + 4
	for i := range n {
		if !h.bot.Alert(incidentNamed(i), alertRestart, alice, fb.fn()) {
			t.Fatal("not taken")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := int(fb.n.Load()) + len(h.alertMessages()); got != n || fb.n.Load() == 0 {
		t.Fatalf("handed back %d, sent %d, of %d taken", fb.n.Load(), len(h.alertMessages()), n)
	}
	if h.bot.Alert(demoIncident(), alertRestart, alice, fb.fn()) {
		t.Fatal("a stopped chat took an alert")
	}
}
